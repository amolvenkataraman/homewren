// SPDX-License-Identifier: AGPL-3.0-or-later

// Command loadtest measures what one homewren can handle: message throughput,
// fan-out to open WebSockets, upload and download bandwidth, and the memory
// cost of idle connections. Run homewren against a throwaway database with a
// high HOMEWREN_AUTH_BURST, pin it to N cores (taskset + GOMAXPROCS), and pass
// its pid so CPU use can be reported per core:
//
//	go run ./tools/loadtest -base https://localhost:18443 -pid <homewren pid> -dur 15s
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

var (
	base     = flag.String("base", "https://localhost:18443", "server origin")
	pid      = flag.Int("pid", 0, "homewren pid, for CPU and memory figures")
	dur      = flag.Duration("dur", 15*time.Second, "length of each timed scenario")
	only     = flag.String("only", "logins,send,fanout,upload,download,idle", "scenarios to run (also bridge-in, bridge-out, bridge-inout, bridge-media, bridge-owners, bridge-mixed, bridge-recovery: see bridges.go)")
	idleConn = flag.Int("idle", 2000, "WebSockets to open in the idle scenario")
	tag      = flag.String("tag", "", "label printed with results")
)

var hc = &http.Client{Transport: &http.Transport{
	TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, // self-signed test certificate
	MaxIdleConnsPerHost: 256,
	ForceAttemptHTTP2:   false,
}}

func call(method, path, tok string, in, out any) (int, time.Duration) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *base+path, body)
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	t := time.Now()
	res, err := hc.Do(req)
	if err != nil {
		panic(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	d := time.Since(t)
	if res.StatusCode >= 400 {
		panic(fmt.Sprintf("%s %s: %d %s", method, path, res.StatusCode, b))
	}
	if out != nil {
		json.Unmarshal(b, out)
	}
	return res.StatusCode, d
}

type user struct{ name, tok string }

var userN atomic.Int64

func newUser(prefix string) user {
	name := fmt.Sprintf("%s%d", prefix, userN.Add(1))
	call("POST", "/v1/auth/register", "", map[string]string{"username": name, "password": "password-" + name}, nil)
	return user{name, login(name)}
}

func login(name string) string {
	var r struct{ Token string }
	call("POST", "/v1/auth/login", "", map[string]string{"username": name, "password": "password-" + name, "device_name": "load"}, &r)
	return r.Token
}

func group(owner user, members []user) string {
	var addrs []string
	for _, m := range members {
		addrs = append(addrs, m.name)
	}
	var c struct{ ID string }
	call("POST", "/v1/conversations", owner.tok, map[string]any{"type": "group", "title": "load", "members": addrs}, &c)
	return c.ID
}

var txn atomic.Int64

func send(tok, conv, text string) time.Duration {
	_, d := call("POST", "/v1/conversations/"+conv+"/messages", tok,
		map[string]any{"txn": fmt.Sprintf("l%d", txn.Add(1)), "type": "msg.text", "body": map[string]string{"text": text}}, nil)
	return d
}

// --- measurement helpers ---

// cpuSeconds is homewren's user+system CPU time so far, from ps (whole seconds
// with hundredths where ps gives them).
func cpuSeconds() float64 {
	if *pid == 0 {
		return 0
	}
	out, err := exec.Command("ps", "-o", "cputimes=", "-p", strconv.Itoa(*pid)).Output()
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return v
}

func rssMB() float64 {
	if *pid == 0 {
		return 0
	}
	out, _ := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(*pid)).Output()
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return v / 1024
}

type meter struct {
	t0   time.Time
	cpu0 float64
	stop chan struct{}
	peak *atomic.Int64 // KB
}

// start begins a timed scenario and samples homewren's RSS four times a second.
func start() meter {
	m := meter{time.Now(), cpuSeconds(), make(chan struct{}), new(atomic.Int64)}
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			if kb := int64(rssMB() * 1024); kb > m.peak.Load() {
				m.peak.Store(kb)
			}
			select {
			case <-m.stop:
				return
			case <-t.C:
			}
		}
	}()
	return m
}

var lastPeakMB, lastEndMB float64

// done returns wall seconds and homewren CPU seconds used, and records peak and current RSS.
func (m meter) done() (float64, float64) {
	close(m.stop)
	lastPeakMB, lastEndMB = float64(m.peak.Load())/1024, rssMB()
	return time.Since(m.t0).Seconds(), cpuSeconds() - m.cpu0
}

func pct(ds []time.Duration) string {
	if len(ds) == 0 {
		return "n=0"
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	p := func(q float64) float64 { return float64(ds[int(q*float64(len(ds)-1))].Microseconds()) / 1000 }
	return fmt.Sprintf("p50 %.1f ms, p99 %.1f ms", p(.5), p(.99))
}

func report(name string, wall, cpu float64, rate float64, unit, extra string) {
	perCore := "n/a"
	if cpu > 0 {
		perCore = fmt.Sprintf("%.0f %s per CPU-second", rate*wall/cpu, unit)
	}
	fmt.Printf("RESULT %s %s: %.0f %s/s | homewren CPU %.0f%% | %s | RAM peak %.0f MB, after %.0f MB | %s\n", *tag, name, rate, unit, 100*cpu/wall, perCore, lastPeakMB, lastEndMB, extra)
}

// --- scenarios ---

// sendScenario: 32 clients post as fast as they can into 16 groups of 10
// with nobody listening: the write path alone.
func sendScenario() {
	owners := make([]user, 16)
	convs := make([]string, 16)
	for i := range owners {
		owners[i] = newUser("s")
		var ms []user
		for j := 0; j < 9; j++ {
			ms = append(ms, newUser("sm"))
		}
		convs[i] = group(owners[i], ms)
	}
	var n atomic.Int64
	var mu sync.Mutex
	var lat []time.Duration
	m := start()
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; time.Now().Before(stop); i++ {
				d := send(owners[w%16].tok, convs[w%16], "load test message about the weekend plans "+strconv.Itoa(i))
				n.Add(1)
				mu.Lock()
				lat = append(lat, d)
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	wall, cpu := m.done()
	report("send (32 clients, no listeners)", wall, cpu, float64(n.Load())/wall, "msg", pct(lat))
}

// fanoutScenario: a 50-member group with every member on 2 WebSockets (100
// sockets); 8 members post continuously; every socket receives every message.
func fanoutScenario() {
	owner := newUser("f")
	var ms []user
	for i := 0; i < 49; i++ {
		ms = append(ms, newUser("fm"))
	}
	conv := group(owner, ms)
	all := append([]user{owner}, ms...)
	wsBase := "wss" + strings.TrimPrefix(*base, "https") + "/v1/ws"
	if strings.HasPrefix(*base, "http://") {
		wsBase = "ws" + strings.TrimPrefix(*base, "http") + "/v1/ws"
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var delivered, bytesIn atomic.Int64
	var mu sync.Mutex
	var lat []time.Duration
	var ready sync.WaitGroup
	for _, u := range all {
		for d := 0; d < 2; d++ {
			tok := u.tok
			if d == 1 {
				tok = login(u.name)
			}
			ready.Add(1)
			go func(tok string) {
				c, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPClient: hc})
				if err != nil {
					panic(err)
				}
				c.SetReadLimit(8 << 20)
				defer c.CloseNow()
				c.Write(ctx, websocket.MessageText, []byte(`{"op":"auth","token":"`+tok+`"}`))
				c.Write(ctx, websocket.MessageText, []byte(`{"op":"sync","after":0}`))
				ready.Done()
				for {
					_, b, err := c.Read(ctx)
					if err != nil {
						return
					}
					bytesIn.Add(int64(len(b)))
					var f struct {
						Op     string
						Events []struct {
							Type string
							Data struct {
								Body struct{ Text string }
							}
						}
					}
					json.Unmarshal(b, &f)
					now := time.Now().UnixNano()
					for _, e := range f.Events {
						if e.Type != "msg.new" {
							continue
						}
						delivered.Add(1)
						if sent, err := strconv.ParseInt(strings.TrimPrefix(e.Data.Body.Text, "t="), 10, 64); err == nil {
							mu.Lock()
							lat = append(lat, time.Duration(now-sent))
							mu.Unlock()
						}
					}
				}
			}(tok)
		}
	}
	ready.Wait()
	time.Sleep(time.Second)
	var sent atomic.Int64
	m := start()
	in0 := bytesIn.Load()
	d0 := delivered.Load()
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(u user) {
			defer wg.Done()
			for time.Now().Before(stop) {
				send(u.tok, conv, "t="+strconv.FormatInt(time.Now().UnixNano(), 10))
				sent.Add(1)
			}
		}(all[w])
	}
	wg.Wait()
	time.Sleep(2 * time.Second) // let deliveries drain
	wall, cpu := m.done()
	wall -= 2
	del := float64(delivered.Load()-d0) / wall
	mbps := float64(bytesIn.Load()-in0) / wall / 1e6 * 8
	report("fan-out (50 members x 2 sockets, 8 senders)", wall, cpu, del, "deliveries",
		fmt.Sprintf("%.0f msg/s sent, %.1f Mbit/s of event frames out, delivery %s", float64(sent.Load())/wall, mbps, pct(lat)))
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// uploadScenario: 8 clients upload distinct 4 MB files (no dedupe shortcut).
func uploadScenario() {
	u := newUser("u")
	var n, bytesUp atomic.Int64
	m := start()
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				b := randBytes(4 << 20)
				req, _ := http.NewRequest("POST", *base+"/v1/media", bytes.NewReader(b))
				req.Header.Set("Authorization", "Bearer "+u.tok)
				req.Header.Set("Content-Type", "application/octet-stream")
				res, err := hc.Do(req)
				if err != nil {
					panic(err)
				}
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode != 200 {
					panic(res.Status)
				}
				n.Add(1)
				bytesUp.Add(int64(len(b)))
			}
		}()
	}
	wg.Wait()
	wall, cpu := m.done()
	mbit := float64(bytesUp.Load()) / wall / 1e6 * 8
	report("upload (8 clients, 4 MB files, TLS)", wall, cpu, mbit, "Mbit", fmt.Sprintf("%.1f files/s", float64(n.Load())/wall))
}

// downloadScenario: 16 clients download one 20 MB file by signed URL.
func downloadScenario() {
	u := newUser("d")
	v := newUser("dv")
	b := randBytes(20 << 20)
	req, _ := http.NewRequest("POST", *base+"/v1/media", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+u.tok)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := hc.Do(req)
	if err != nil {
		panic(err)
	}
	var f struct{ ID string }
	json.NewDecoder(res.Body).Decode(&f)
	res.Body.Close()
	var dc struct{ ID string }
	call("POST", "/v1/conversations", u.tok, map[string]any{"type": "direct", "members": []string{v.name}}, &dc)
	var msg struct {
		Files []struct{ URL string }
	}
	call("POST", "/v1/conversations/"+dc.ID+"/messages", u.tok, map[string]any{"txn": "dl", "type": "msg.file", "files": []map[string]string{{"id": f.ID}}}, &msg)
	url := msg.Files[0].URL
	var bytesDown atomic.Int64
	m := start()
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				res, err := hc.Get(url)
				if err != nil {
					panic(err)
				}
				n, _ := io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode != 200 {
					panic(res.Status)
				}
				bytesDown.Add(n)
			}
		}()
	}
	wg.Wait()
	wall, cpu := m.done()
	report("download (16 clients, 20 MB file, TLS)", wall, cpu, float64(bytesDown.Load())/wall/1e6*8, "Mbit", "")
}

// idleScenario: open many authenticated WebSockets and measure memory per socket.
func idleScenario() {
	u := newUser("i")
	wsBase := "wss" + strings.TrimPrefix(*base, "https") + "/v1/ws"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.Sleep(2 * time.Second)
	rss0 := rssMB()
	var open atomic.Int64
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	tok := u.tok // one device, many sockets: logging in 2000 times would only measure argon2
	for i := 0; i < *idleConn; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			c, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPClient: hc})
			<-sem
			if err != nil {
				return
			}
			c.Write(ctx, websocket.MessageText, []byte(`{"op":"auth","token":"`+tok+`"}`))
			c.Write(ctx, websocket.MessageText, []byte(`{"op":"sync","after":0}`))
			open.Add(1)
			go func() {
				for {
					if _, _, err := c.Read(ctx); err != nil {
						return
					}
				}
			}()
		}()
	}
	wg.Wait()
	time.Sleep(3 * time.Second)
	rss1 := rssMB()
	m := start()
	time.Sleep(10 * time.Second)
	wall, cpu := m.done()
	fmt.Printf("RESULT %s idle: %d WebSockets open | homewren RSS %.0f MB -> %.0f MB (%.1f KB per socket) | idle CPU %.1f%%\n",
		*tag, open.Load(), rss0, rss1, (rss1-rss0)*1024/float64(open.Load()), 100*cpu/wall)
}

// loginScenario: 48 clients log in at once, repeatedly: a burst of argon2id
// hashes (64 MiB each), capped server-side so memory stays bounded.
func loginScenario() {
	u := newUser("l")
	var n atomic.Int64
	var mu sync.Mutex
	var lat []time.Duration
	m := start()
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for w := 0; w < 48; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				t := time.Now()
				login(u.name)
				mu.Lock()
				lat = append(lat, time.Since(t))
				mu.Unlock()
				n.Add(1)
			}
		}()
	}
	wg.Wait()
	wall, cpu := m.done()
	report("login storm (48 at once, argon2id 64 MiB)", wall, cpu, float64(n.Load())/wall, "logins", pct(lat))
}

func main() {
	flag.Parse()
	fmt.Printf("RESULT %s baseline: homewren RSS %.0f MB before the test\n", *tag, rssMB())
	for _, s := range strings.Split(*only, ",") {
		switch s {
		case "send":
			sendScenario()
		case "fanout":
			fanoutScenario()
		case "upload":
			uploadScenario()
		case "download":
			downloadScenario()
		case "idle":
			idleScenario()
		case "logins":
			loginScenario()
		case "bridge-in", "bridge-out", "bridge-inout", "bridge-media", "bridge-owners", "bridge-mixed", "bridge-recovery":
			bridgeScenario(s)
		default:
			fmt.Fprintln(os.Stderr, "unknown scenario", s)
			os.Exit(2)
		}
	}
}
