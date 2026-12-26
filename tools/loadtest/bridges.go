// SPDX-License-Identifier: AGPL-3.0-or-later

// Bridge scenarios: the Discord bridge and the Matrix gateway (homewren-bridges)
// between homewren and fake networks, all on loopback. The fakes are separate
// processes (homewren-bridges/discord/cmd/fakediscord, homewren-bridges/matrix/fakehs)
// pinned to other cores; this tool starts the bridges itself, pinned with
// taskset to -bridge-cpus and GOMAXPROCS=1, so it can kill and restart them.
// Every message carries "t=<unix ns> k=<id>": latency is measured from the
// moment the fake network is asked to send to the moment the other end has
// it, and k proves exactly-once delivery. See README.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

var (
	fakeDiscord = flag.String("fakediscord", "http://127.0.0.1:18501", "fakediscord control URL")
	fakeHS      = flag.String("fakehs", "http://127.0.0.1:18502", "fakehs control URL")
	binDir      = flag.String("bin", ".", "directory with homewren-discord and hcp-matrix")
	bridgeCPUs  = flag.String("bridge-cpus", "", "taskset CPU list for the bridges (empty: unpinned)")
	workDir     = flag.String("work", "", "directory for the bridges' state and logs")
	caCert      = flag.String("cacert", "", "homewren's certificate, trusted by the bridges (SSL_CERT_FILE)")
	cryptoDB    = flag.String("crypto-db", "", "Matrix crypto store URL with %s for the owner (empty: none, so encrypted rooms aren't bridged)")
	owners      = flag.Int("owners", 1, "household members who each run their own bridges")
	nets        = flag.String("nets", "discord,matrix", "bridges each owner runs (none: no bridges, for baselines)")
	rate        = flag.Float64("rate", 50, "messages per second offered, per network")
	chats       = flag.Int("chats", 4, "Discord channels and Matrix rooms per bridge")
	remotes     = flag.Int("remotes", 5, "remote people in each chat")
	listeners   = flag.Int("listeners", 3, "household members on each portal, each holding a WebSocket (the owner included)")
	encrypted   = flag.Bool("encrypted", false, "make the Matrix rooms end-to-end encrypted")
	fileSizes   = flag.String("sizes", "100000,500000,2000000", "file sizes for bridge-media, in bytes")
	idleFor     = flag.Duration("idle-for", 60*time.Second, "how long bridge-owners measures idle")
	killNet     = flag.String("kill", "discord", "bridge-recovery: which bridge to kill -9")
	downFor     = flag.Duration("down", 5*time.Second, "bridge-recovery: how long it stays down")
	builtinMx   = flag.Bool("builtin-matrix", false, "use homewren's built-in Matrix bridge (one worker, homewren's child) instead of hcp-matrix processes; homewren needs -insecure-plaintext-for-testing for the loopback fakehs")
)

var household = []string{"alice", "bob", "charlie", "dave", "eve", "frank", "grace", "heidi", "ivan"}

var tk = regexp.MustCompile(`t=(\d+) k=([\w.-]+)`)

// --- HTTP helpers that return errors instead of panicking ---

func try(method, u, tok, actAs string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, u, body)
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("%s %s: %d %s", method, u, res.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// --- processes: CPU and memory from top and ps ---

// procCPU returns CPU seconds (TIME+, hundredths) and RSS in KB per pid.
func procCPU(pids []int) map[int][2]float64 {
	out := map[int][2]float64{}
	for i := 0; i < len(pids); i += 20 {
		chunk := pids[i:min(i+20, len(pids))]
		var ps []string
		for _, p := range chunk {
			ps = append(ps, strconv.Itoa(p))
		}
		b, _ := exec.Command("top", "-b", "-n1", "-w", "512", "-p", strings.Join(ps, ",")).Output()
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) < 12 {
				continue
			}
			p, err := strconv.Atoi(f[0])
			if err != nil || !slices.Contains(chunk, p) {
				continue
			}
			ms := strings.SplitN(f[10], ":", 2)
			if len(ms) != 2 {
				continue
			}
			m, _ := strconv.ParseFloat(ms[0], 64)
			s, _ := strconv.ParseFloat(ms[1], 64)
			out[p] = [2]float64{m*60 + s, 0}
		}
		b, _ = exec.Command("ps", "-o", "pid=,rss=", "-p", strings.Join(ps, ",")).Output()
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) != 2 {
				continue
			}
			p, _ := strconv.Atoi(f[0])
			kb, _ := strconv.ParseFloat(f[1], 64)
			v := out[p]
			v[1] = kb
			out[p] = v
		}
	}
	return out
}

// pmeter measures CPU seconds used and peak RSS of several processes.
type pmeter struct {
	t0   time.Time
	cpu0 map[int][2]float64
	pids []int
	stop chan struct{}
	mu   sync.Mutex
	peak map[int]float64 // KB
	wg   sync.WaitGroup
}

func pstart(pids []int) *pmeter {
	m := &pmeter{t0: time.Now(), cpu0: procCPU(pids), pids: pids, stop: make(chan struct{}), peak: map[int]float64{}}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			s := procCPU(m.pids)
			m.mu.Lock()
			for p, v := range s {
				m.peak[p] = max(m.peak[p], v[1])
			}
			m.mu.Unlock()
			select {
			case <-m.stop:
				return
			case <-t.C:
			}
		}
	}()
	return m
}

type pusage struct {
	wall   float64
	cpu    map[int]float64 // seconds
	peakMB map[int]float64
	endMB  map[int]float64
}

func (m *pmeter) done() pusage {
	close(m.stop)
	m.wg.Wait()
	end := procCPU(m.pids)
	u := pusage{wall: time.Since(m.t0).Seconds(), cpu: map[int]float64{}, peakMB: map[int]float64{}, endMB: map[int]float64{}}
	for _, p := range m.pids {
		u.cpu[p] = end[p][0] - m.cpu0[p][0]
		u.peakMB[p] = max(m.peak[p], end[p][1]) / 1024
		u.endMB[p] = end[p][1] / 1024
	}
	return u
}

// --- the bridges ---

type bproc struct {
	net, owner string
	args, env  []string
	cmd        *exec.Cmd
	log        *os.File
	exited     chan struct{}
	// builtin: homewren's Matrix worker, homewren's child (-builtin-matrix); homewren
	// starts and restarts it, this tool only finds and kills it.
	builtin bool
}

// workerPID finds homewren's bridge worker (homewren's only child process).
func workerPID() int {
	b, _ := exec.Command("ps", "-o", "pid=", "--ppid", strconv.Itoa(*pid)).Output()
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil {
			return n
		}
	}
	return 0
}

func (b *bproc) name() string { return b.net + "-" + b.owner }

func (b *bproc) start() {
	if b.builtin {
		// homewren restarts its worker itself: wait for it.
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if workerPID() != 0 {
				return
			}
		}
		panic("homewren's bridge worker didn't come back")
	}
	argv := b.args
	if *bridgeCPUs != "" {
		argv = append([]string{"taskset", "-c", *bridgeCPUs}, argv...)
	}
	b.cmd = exec.Command(argv[0], argv[1:]...)
	b.cmd.Env = b.env
	b.cmd.Stdout, b.cmd.Stderr = b.log, b.log
	must(b.cmd.Start())
	if f, err := os.OpenFile(filepath.Join(*workDir, "pids"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		fmt.Fprintln(f, b.cmd.Process.Pid) // for cleanup if this tool crashes
		f.Close()
	}
	b.exited = make(chan struct{})
	go func(c *exec.Cmd, ch chan struct{}) { c.Wait(); close(ch) }(b.cmd, b.exited)
}

func (b *bproc) pid() int {
	if b.builtin {
		return workerPID()
	}
	return b.cmd.Process.Pid
}

// kill9 kills the bridge by its pid (this tool's own child only).
func (b *bproc) kill9() {
	if b.builtin {
		if p := workerPID(); p != 0 {
			syscall.Kill(p, syscall.SIGKILL) // homewren's child, which homewren restarts
			for workerPID() == p {
				time.Sleep(10 * time.Millisecond)
			}
		}
		return
	}
	b.cmd.Process.Signal(syscall.SIGKILL)
	<-b.exited
}

func (b *bproc) stop() {
	if b.builtin {
		return // homewren stops its worker
	}
	b.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-b.exited:
	case <-time.After(10 * time.Second):
		b.kill9()
	}
}

type portal struct {
	net, owner, conv, title string
	fake                    int    // Discord: the fake's index
	remote                  string // Discord channel id, or Matrix room id
	members                 []user // household members on it, the owner first
}

type rig struct {
	people  map[string]user
	procs   []*bproc
	portals []*portal
	byConv  map[string]*portal
	fakes   map[string]int // owner → Discord fake index
	hsURL   string

	builtinOnce sync.Once

	// deliveries to household WebSockets
	mu       sync.Mutex
	lat      []time.Duration
	byNet    map[string]int64
	first    map[string]time.Time      // k → first delivery to the owner
	ids      map[string]map[string]int // k → message ids seen at the owner
	frames   atomic.Int64
	deliv    atomic.Int64
	ownerOf  map[string]string // conv → owner
	cancelWS context.CancelFunc
}

func registerPerson(name string) user {
	_ = try("POST", *base+"/v1/auth/register", "", "", map[string]string{"username": name, "password": "password-" + name,
		"display_name": strings.ToUpper(name[:1]) + name[1:]}, nil)
	return user{name, login(name)}
}

func newRig() *rig {
	r := &rig{people: map[string]user{}, byConv: map[string]*portal{}, fakes: map[string]int{}, byNet: map[string]int64{},
		first: map[string]time.Time{}, ids: map[string]map[string]int{}, ownerOf: map[string]string{}}
	n := min(max(*owners, 1), len(household))
	for _, name := range household[:max(n, min(*listeners, len(household)))] {
		r.people[name] = registerPerson(name)
	}
	if *workDir == "" {
		*workDir, _ = os.MkdirTemp("", "homewren-bridge-load-")
	}
	if strings.Contains(*nets, "matrix") {
		var info struct{ URL string }
		must(try("GET", *fakeHS+"/info", "", "", nil, &info))
		r.hsURL = info.URL
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		owner := household[i]
		for _, net := range strings.Split(*nets, ",") {
			wg.Add(1)
			go func(owner, net string) {
				defer wg.Done()
				switch net {
				case "discord":
					r.addDiscord(owner)
				case "matrix":
					r.addMatrix(owner)
				}
			}(owner, net)
		}
	}
	wg.Wait()
	// Each owner adds household members to their group portals (labelled
	// relay, spec §10.6), so several WebSockets receive every message.
	for _, p := range r.portals {
		p.members = []user{r.people[p.owner]}
		start := slices.Index(household, p.owner)
		for j := 1; j < *listeners; j++ {
			m := household[(start+j)%len(household)]
			if _, ok := r.people[m]; !ok {
				r.people[m] = registerPerson(m)
			}
			must(try("POST", *base+"/v1/conversations/"+p.conv+"/members", r.people[p.owner].tok, "", map[string]string{"addr": m}, nil))
			p.members = append(p.members, r.people[m])
		}
		r.byConv[p.conv] = p
		r.ownerOf[p.conv] = p.owner
	}
	return r
}

func (r *rig) newProc(net, owner string, args, env []string) *bproc {
	dir := filepath.Join(*workDir, net+"-"+owner)
	logf, err := os.OpenFile(filepath.Join(dir, "bridge.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	must(err)
	env = append(env, "GOMAXPROCS=1", "PATH="+os.Getenv("PATH"), "HOME="+dir)
	if *caCert != "" {
		env = append(env, "SSL_CERT_FILE="+*caCert)
	}
	b := &bproc{net: net, owner: owner, args: args, env: env, log: logf}
	r.mu.Lock()
	r.procs = append(r.procs, b)
	r.mu.Unlock()
	return b
}

func createBridge(owner user, net string, federated bool, reaches []string) string {
	var out struct{ Token string }
	must(try("POST", *base+"/v1/me/bridges", owner.tok, "", map[string]any{"net": net, "name": strings.ToUpper(net[:1]) + net[1:],
		"federated": federated, "reaches": reaches}, &out))
	return out.Token
}

func (r *rig) addDiscord(owner string) {
	var f struct {
		ID                int
		API, Gateway, CDN string
		Token             string
		Channels, Users   []string
	}
	must(try("POST", *fakeDiscord+"/fakes", "", "", map[string]int{"channels": *chats, "users": *remotes}, &f))
	tok := createBridge(r.people[owner], "discord", false, []string{"127.0.0.1"})
	dir := filepath.Join(*workDir, "discord-"+owner)
	must(os.MkdirAll(dir, 0o700))
	var links []map[string]string
	for _, c := range f.Channels {
		links = append(links, map[string]string{"channel": c})
	}
	cfg, _ := json.Marshal(map[string]any{"hfcp_url": *base + "/v1", "discord_api": f.API, "discord_gateway": f.Gateway,
		"discord_cdn": []string{f.CDN}, "state": filepath.Join(dir, "discord-state.json"), "links": links})
	must(os.WriteFile(filepath.Join(dir, "discord-bridge.json"), cfg, 0o600))
	b := r.newProc("discord", owner, []string{filepath.Join(*binDir, "homewren-discord"), "-config", filepath.Join(dir, "discord-bridge.json")},
		[]string{"HOMEWREN_BRIDGE_TOKEN=" + tok, "DISCORD_BOT_TOKEN=" + f.Token})
	b.start()
	// The bridge links its channels at start: wait for the portals.
	for i, c := range f.Channels {
		conv := r.waitConv(owner, fmt.Sprintf("#busy-%d", i+1))
		r.addPortal(&portal{net: "discord", owner: owner, conv: conv, title: fmt.Sprintf("#busy-%d", i+1), fake: f.ID, remote: c})
	}
	r.mu.Lock()
	r.fakes[owner] = f.ID
	r.mu.Unlock()
}

func (r *rig) addPortal(p *portal) {
	r.mu.Lock()
	r.portals = append(r.portals, p)
	r.mu.Unlock()
}

func (r *rig) waitConv(owner, title string) string {
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		var cs []struct{ ID, Title string }
		if try("GET", *base+"/v1/conversations", r.people[owner].tok, "", nil, &cs) == nil {
			for _, c := range cs {
				if c.Title == title {
					return c.ID
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	panic("no portal " + title + " for " + owner)
}

// addBuiltinMatrix sets up the owner's built-in Matrix bridge (spec
// §10.10): a Matrix account on fakehs, POST /me/bridges {builtin}, and the
// login form's call. One worker process serves every owner.
func (r *rig) addBuiltinMatrix(owner string) {
	r.builtinOnce.Do(func() {
		must(try("PATCH", *base+"/v1/admin/bridges/builtin/matrix", r.people[household[0]].tok, "", map[string]any{"mode": "everyone"}, nil))
		b := &bproc{net: "matrix", owner: "all", builtin: true}
		r.mu.Lock()
		r.procs = append(r.procs, b)
		r.mu.Unlock()
	})
	pw := "mx-password-" + owner
	must(try("POST", r.hsURL+"/_matrix/client/v3/register", "", "", map[string]any{"username": owner, "password": pw,
		"auth": map[string]string{"type": "m.login.registration_token", "token": "let-me-in"}}, nil))
	var cr struct{ Bridge struct{ ID string } }
	must(try("POST", *base+"/v1/me/bridges", r.people[owner].tok, "", map[string]any{"builtin": "matrix",
		"account": "@" + owner + ":home.example", "homeserver": r.hsURL}, &cr))
	must(try("POST", *base+"/v1/me/bridges/"+cr.Bridge.ID+"/login", r.people[owner].tok, "", map[string]any{"password": pw}, nil))
	r.matrixRooms(owner)
}

func (r *rig) addMatrix(owner string) {
	if *builtinMx {
		r.addBuiltinMatrix(owner)
		return
	}
	tok := createBridge(r.people[owner], "matrix", true, []string{"home.example"})
	dir := filepath.Join(*workDir, "matrix-"+owner)
	must(os.MkdirAll(dir, 0o700))
	key, err := exec.Command(filepath.Join(*binDir, "hcp-matrix"), "gen-key").Output()
	must(err)
	env := []string{"HCPM_SECRET_KEY=" + strings.TrimSpace(string(key)), "HCPM_HCP_API=" + *base + "/v1", "HCPM_HCP_TOKEN=" + tok,
		"HCPM_STORE=" + filepath.Join(dir, "hcp-matrix-state.json"), "HCPM_HOMESERVER=" + r.hsURL, "HCPM_REGISTRATION_TOKEN=let-me-in"}
	if *cryptoDB != "" {
		env = append(env, "HCPM_CRYPTO_DB="+fmt.Sprintf(*cryptoDB, owner))
	}
	b := r.newProc("matrix", owner, []string{filepath.Join(*binDir, "hcp-matrix"), "run"}, env)
	reg := exec.Command(filepath.Join(*binDir, "hcp-matrix"), "register")
	reg.Env = b.env
	if out, err := reg.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("hcp-matrix register for %s: %v\n%s", owner, err, out))
	}
	b.start()
	r.matrixRooms(owner)
}

// matrixRooms makes the owner's rooms on fakehs and waits for the portals.
func (r *rig) matrixRooms(owner string) {
	for i := 0; i < *chats; i++ {
		title := fmt.Sprintf("room-%d", i+1)
		var out struct{ Room string }
		must(try("POST", *fakeHS+"/rooms", "", "", map[string]any{"owner": "@" + owner + ":home.example", "remotes": *remotes,
			"encrypted": *encrypted, "name": title}, &out))
		conv := r.waitConv(owner, title)
		r.addPortal(&portal{net: "matrix", owner: owner, conv: conv, title: title, remote: out.Room})
	}
}

func (r *rig) pids() []int {
	var ps []int
	if *pid != 0 {
		ps = append(ps, *pid)
	}
	for _, b := range r.procs {
		ps = append(ps, b.pid())
	}
	return ps
}

func (r *rig) stopAll() {
	if r.cancelWS != nil {
		r.cancelWS()
	}
	var wg sync.WaitGroup
	for _, b := range r.procs {
		wg.Add(1)
		go func(b *bproc) { defer wg.Done(); b.stop() }(b)
	}
	wg.Wait()
}

// --- household WebSockets ---

func (r *rig) listen() {
	ctx, cancel := context.WithCancel(context.Background())
	r.cancelWS = cancel
	wsBase := "wss" + strings.TrimPrefix(*base, "https") + "/v1/ws"
	if strings.HasPrefix(*base, "http://") {
		wsBase = "ws" + strings.TrimPrefix(*base, "http") + "/v1/ws"
	}
	var ready sync.WaitGroup
	for name, u := range r.people {
		ready.Add(1)
		go func(name, tok string) {
			c, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPClient: hc})
			must(err)
			c.SetReadLimit(32 << 20)
			defer c.CloseNow()
			c.Write(ctx, websocket.MessageText, []byte(`{"op":"auth","token":"`+tok+`"}`))
			var s struct{ Seq int64 }
			must(try("GET", *base+"/v1/sync?limit=1", tok, "", nil, &s))
			c.Write(ctx, websocket.MessageText, []byte(`{"op":"sync","after":`+strconv.FormatInt(s.Seq, 10)+`}`))
			ready.Done()
			for {
				_, b, err := c.Read(ctx)
				if err != nil {
					return
				}
				r.frames.Add(1)
				var f struct {
					Events []struct {
						Type string
						Conv string
						Data struct {
							ID   string
							Body struct{ Text string }
						}
					}
				}
				json.Unmarshal(b, &f)
				now := time.Now()
				for _, e := range f.Events {
					if e.Type != "msg.new" {
						continue
					}
					m := tk.FindStringSubmatch(e.Data.Body.Text)
					if m == nil {
						continue
					}
					p := r.byConv[e.Conv]
					if p == nil || outKey(m[2]) {
						continue // not a portal, or the household's own message
					}
					sent, _ := strconv.ParseInt(m[1], 10, 64)
					r.deliv.Add(1)
					r.mu.Lock()
					r.lat = append(r.lat, now.Sub(time.Unix(0, sent)))
					if name == p.owner {
						k := m[2]
						if r.ids[k] == nil {
							r.ids[k] = map[string]int{}
							r.first[k] = now
							r.byNet[p.net]++
						}
						r.ids[k][e.Data.ID]++
					}
					r.mu.Unlock()
				}
			}
		}(name, u.tok)
	}
	ready.Wait()
}

// --- driving traffic ---

// pace calls fn(i) at rate per second for d, each in its own goroutine
// (at most 512 at once), and returns how many it started.
func pace(rate float64, d time.Duration, fn func(i int)) int {
	sem := make(chan struct{}, 512)
	var wg sync.WaitGroup
	t0 := time.Now()
	i := 0
	for ; ; i++ {
		at := t0.Add(time.Duration(float64(i) / rate * float64(time.Second)))
		if at.Sub(t0) >= d {
			break
		}
		time.Sleep(time.Until(at))
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			fn(i)
		}(i)
	}
	wg.Wait()
	return i
}

func (r *rig) portalsOf(net string) []*portal {
	var ps []*portal
	for _, p := range r.portals {
		if p.net == net {
			ps = append(ps, p)
		}
	}
	return ps
}

var sendErrs atomic.Int64

// remoteSay makes a remote person post into p's chat on the fake network.
func remoteSay(p *portal, who int, text string, fileBytes int) {
	var err error
	if p.net == "discord" {
		err = try("POST", fmt.Sprintf("%s/fakes/%d/say", *fakeDiscord, p.fake), "", "", map[string]any{"channel": p.remote, "user": who, "text": text, "file_bytes": fileBytes}, nil)
	} else {
		err = try("POST", *fakeHS+"/rooms/"+url.PathEscape(p.remote)+"/say", "", "", map[string]any{"user": who, "text": text, "file_bytes": fileBytes}, nil)
	}
	if err != nil && sendErrs.Add(1) <= 5 {
		fmt.Fprintln(os.Stderr, "remote say:", err)
	}
}

var kseq atomic.Int64

// outKey: keys of messages household members send (o…, bo…, ro…), as
// opposed to those from the fake networks (i…, bi…, ri…).
func outKey(k string) bool {
	return strings.HasPrefix(k, "o") || strings.HasPrefix(k, "bo") || strings.HasPrefix(k, "ro")
}

func stamp(prefix string) (string, string) {
	k := fmt.Sprintf("%s%d", prefix, kseq.Add(1))
	return fmt.Sprintf("t=%d k=%s", time.Now().UnixNano(), k), k
}

// inbound floods every net's portals at -rate each for d.
func (r *rig) inbound(d time.Duration, fileBytes int) map[string]int {
	sent := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, net := range strings.Split(*nets, ",") {
		ps := r.portalsOf(net)
		if len(ps) == 0 {
			continue
		}
		wg.Add(1)
		go func(net string) {
			defer wg.Done()
			n := pace(*rate, d, func(i int) {
				p := ps[i%len(ps)]
				text, _ := stamp("i" + net[:1])
				remoteSay(p, (i/len(ps))%*remotes, text, fileBytes)
			})
			mu.Lock()
			sent[net] = n
			mu.Unlock()
		}(net)
	}
	wg.Wait()
	return sent
}

// fetched is what the fake networks received from the bridges.
type fetched struct {
	at  time.Time
	k   string
	lat time.Duration
	net string
}

type collector struct {
	mu      sync.Mutex
	next    map[string]int
	got     []fetched
	seen    map[string]int // k → times received
	stopped chan struct{}
}

// collect polls the fakes for what the bridges posted until stop.
func (r *rig) collect() (*collector, func()) {
	c := &collector{next: map[string]int{}, seen: map[string]int{}, stopped: make(chan struct{})}
	stop := make(chan struct{})
	poll := func(record bool) {
		srcs := map[string]string{}
		for _, id := range r.fakes {
			srcs[fmt.Sprintf("%s/fakes/%d/received", *fakeDiscord, id)] = "discord"
		}
		if r.hsURL != "" {
			srcs[*fakeHS+"/received"] = "matrix"
		}
		for src, net := range srcs {
			var out struct {
				Next  int
				Items []struct {
					Content, Body string
					At            int64
				}
			}
			c.mu.Lock()
			after := c.next[src]
			c.mu.Unlock()
			if try("GET", src+"?after="+strconv.Itoa(after), "", "", nil, &out) != nil {
				continue
			}
			c.mu.Lock()
			c.next[src] = out.Next
			if !record {
				out.Items = nil // what earlier scenarios left
			}
			for _, it := range out.Items {
				m := tk.FindStringSubmatch(it.Content + it.Body)
				if m == nil {
					continue
				}
				sent, _ := strconv.ParseInt(m[1], 10, 64)
				c.seen[m[2]]++
				c.got = append(c.got, fetched{time.Unix(0, it.At), m[2], time.Duration(it.At - sent), net})
			}
			c.mu.Unlock()
		}
	}
	poll(false) // start after what the fakes already hold
	go func() {
		defer close(c.stopped)
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				poll(true)
				return
			case <-t.C:
				poll(true)
			}
		}
	}()
	return c, func() { close(stop); <-c.stopped }
}

// outbound has household members post into every net's portals at -rate
// each for d.
func (r *rig) outbound(d time.Duration, fileBytes int) map[string]int {
	sent := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, net := range strings.Split(*nets, ",") {
		ps := r.portalsOf(net)
		if len(ps) == 0 {
			continue
		}
		wg.Add(1)
		go func(net string) {
			defer wg.Done()
			n := pace(*rate, d, func(i int) {
				p := ps[i%len(ps)]
				u := p.members[(i/len(ps))%len(p.members)]
				text, k := stamp("o" + net[:1])
				msg := map[string]any{"txn": k, "type": "msg.text", "body": map[string]string{"text": text}}
				if fileBytes > 0 { // one upload per message, as a person would
					var f struct{ ID string }
					req, _ := http.NewRequest("POST", *base+"/v1/media", bytes.NewReader(fakePNG(fileBytes, i)))
					req.Header.Set("Authorization", "Bearer "+u.tok)
					req.Header.Set("Content-Type", "image/png")
					res, err := hc.Do(req)
					if err != nil {
						sendErrs.Add(1)
						return
					}
					json.NewDecoder(res.Body).Decode(&f)
					res.Body.Close()
					text, k = stamp("o" + net[:1]) // time from the send, not the upload
					msg = map[string]any{"txn": k, "type": "msg.file", "body": map[string]string{"text": text},
						"files": []map[string]string{{"id": f.ID, "name": "photo.png"}}}
				}
				if err := try("POST", *base+"/v1/conversations/"+p.conv+"/messages", u.tok, "", msg, nil); err != nil && sendErrs.Add(1) <= 5 {
					fmt.Fprintln(os.Stderr, "send:", err)
				}
			})
			mu.Lock()
			sent[net] = n
			mu.Unlock()
		}(net)
	}
	wg.Wait()
	return sent
}

// fakePNG is n bytes with a PNG signature, distinct per i (no dedupe).
func fakePNG(n, i int) []byte {
	b := make([]byte, n)
	copy(b, "\x89PNG\r\n\x1a\n")
	copy(b[8:], strconv.Itoa(i))
	return b
}

// drain waits until count stops growing for quiet (or reaches want), at most max.
func drain(count func() int64, want int64, quiet, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	last, lastAt := count(), time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		n := count()
		if n >= want {
			return
		}
		if n != last {
			last, lastAt = n, time.Now()
		} else if time.Since(lastAt) > quiet {
			return
		}
	}
}

// --- reporting ---

func (r *rig) cpuLine(u pusage, msgs map[string]int64) string {
	var total int64
	for _, n := range msgs {
		total += n
	}
	var parts []string
	per := func(cpu float64, n int64) string {
		if n == 0 {
			return "-"
		}
		return fmt.Sprintf("%.2f ms/msg", cpu*1000/float64(n))
	}
	if *pid != 0 {
		parts = append(parts, fmt.Sprintf("homewren %.0f%% %s RSS %.0f/%.0f MB", 100*u.cpu[*pid]/u.wall, per(u.cpu[*pid], total), u.peakMB[*pid], u.endMB[*pid]))
	}
	// Sum the bridges per net; show each one when there are few.
	type agg struct {
		cpu, peak, end float64
		n              int
	}
	sums := map[string]*agg{}
	for _, b := range r.procs {
		a := sums[b.net]
		if a == nil {
			a = &agg{}
			sums[b.net] = a
		}
		a.cpu += u.cpu[b.pid()]
		a.peak += u.peakMB[b.pid()]
		a.end += u.endMB[b.pid()]
		a.n++
	}
	for _, net := range strings.Split(*nets, ",") {
		a := sums[net]
		if a == nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s x%d %.0f%% %s RSS %.0f/%.0f MB (each %.1f MB)", net, a.n, 100*a.cpu/u.wall, per(a.cpu, msgs[net]), a.peak, a.end, a.peak/float64(a.n)))
	}
	return strings.Join(parts, " | ")
}

func durPct(ds []time.Duration) string {
	if len(ds) == 0 {
		return "n=0"
	}
	ds = slices.Clone(ds)
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	p := func(q float64) float64 { return float64(ds[int(q*float64(len(ds)-1))].Microseconds()) / 1000 }
	return fmt.Sprintf("p50 %.1f ms, p99 %.1f ms, max %.0f ms (n=%d)", p(.5), p(.99), p(1), len(ds))
}

func (r *rig) resetIn() {
	r.mu.Lock()
	r.lat, r.byNet, r.first, r.ids = nil, map[string]int64{}, map[string]time.Time{}, map[string]map[string]int{}
	r.mu.Unlock()
	r.deliv.Store(0)
}

func (r *rig) unique() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(len(r.ids))
}

// --- scenarios ---

func (r *rig) runIn(label string, fileBytes int) {
	r.resetIn()
	m := pstart(r.pids())
	t0 := time.Now()
	sent := r.inbound(*dur, fileBytes)
	var want int64
	for _, n := range sent {
		want += int64(n)
	}
	drain(r.unique, want, 5*time.Second, 120*time.Second)
	u := m.done()
	r.mu.Lock()
	var last time.Time
	for _, t := range r.first {
		if t.After(last) {
			last = t
		}
	}
	got := map[string]int64{}
	for k, v := range r.byNet {
		got[k] = v
	}
	lat := slices.Clone(r.lat)
	dups := 0
	for _, ids := range r.ids {
		if len(ids) > 1 {
			dups++
		}
	}
	r.mu.Unlock()
	span := last.Sub(t0).Seconds()
	var tot int64
	for _, n := range got {
		tot += n
	}
	fmt.Printf("RESULT %s %s: offered %v/s per net for %s, sent %v, delivered %v (%d dup) = %.0f msg/s, %.0f WS deliveries/s | latency %s | %s\n",
		*tag, label, *rate, *dur, sent, got, dups, float64(tot)/span, float64(r.deliv.Load())/span, durPct(lat), r.cpuLine(u, got))
}

func (r *rig) runOut(label string, fileBytes int) {
	c, stop := r.collect()
	m := pstart(r.pids())
	t0 := time.Now()
	sent := r.outbound(*dur, fileBytes)
	var want int64
	for _, n := range sent {
		want += int64(n)
	}
	drain(func() int64 { c.mu.Lock(); defer c.mu.Unlock(); return int64(len(c.seen)) }, want, 5*time.Second, 120*time.Second)
	u := m.done()
	stop()
	got := map[string]int64{}
	var lat []time.Duration
	var last time.Time
	dups := 0
	for _, f := range c.got {
		lat = append(lat, f.lat)
		if f.at.After(last) {
			last = f.at
		}
	}
	firstNet := map[string]bool{}
	for _, f := range c.got {
		if !firstNet[f.k] {
			firstNet[f.k] = true
			got[f.net]++
		}
	}
	for _, n := range c.seen {
		if n > 1 {
			dups++
		}
	}
	span := last.Sub(t0).Seconds()
	var tot int64
	for _, n := range got {
		tot += n
	}
	fmt.Printf("RESULT %s %s: offered %v/s per net for %s, sent %v, reached the fake network %v (%d dup) = %.0f msg/s | latency %s | %s\n",
		*tag, label, *rate, *dur, sent, got, dups, float64(tot)/span, durPct(lat), r.cpuLine(u, got))
}

func bridgeScenario(name string) {
	r := newRig()
	defer r.stopAll()
	r.listen()
	time.Sleep(6 * time.Second) // homewren returns the logins' argon2 memory after 5 s
	enc := ""
	if *encrypted {
		enc = " e2ee"
		// Proof that the rooms were encrypted on the wire: what the clients
		// (the gateway and the remote people) sent, by event type.
		defer func() {
			var st struct {
				SentByType map[string]int `json:"sent_by_type"`
			}
			if try("GET", *fakeHS+"/stats", "", "", nil, &st) == nil {
				fmt.Printf("RESULT %s homeserver received, by type: %v\n", *tag, st.SentByType)
			}
		}()
	}
	switch name {
	case "bridge-in":
		r.runIn("bridge-in"+enc, 0)
	case "bridge-out":
		r.runOut("bridge-out"+enc, 0)
	case "bridge-inout":
		r.runIn("bridge-in"+enc, 0)
		r.runOut("bridge-out"+enc, 0)
	case "bridge-media":
		for _, s := range strings.Split(*fileSizes, ",") {
			n, _ := strconv.Atoi(s)
			r.runIn(fmt.Sprintf("bridge-media-in %d KB%s", n/1000, enc), n)
			r.runOut(fmt.Sprintf("bridge-media-out %d KB%s", n/1000, enc), n)
		}
	case "bridge-owners":
		r.owners()
	case "bridge-mixed":
		r.mixed()
	case "bridge-recovery":
		r.recovery()
	}
}

// owners: many owners' bridges, mostly idle, then bursts.
func (r *rig) owners() {
	time.Sleep(5 * time.Second)
	m := pstart(r.pids())
	time.Sleep(*idleFor)
	u := m.done()
	fmt.Printf("RESULT %s bridge-owners idle %s: %d bridges, %d portals | %s\n", *tag, *idleFor, len(r.procs), len(r.portals), r.cpuLine(u, nil))
	for _, b := range r.procs {
		fmt.Printf("RESULT %s   idle %s: CPU %.2f%% (%.0f ms over %s), RSS %.1f MB\n", *tag, b.name(), 100*u.cpu[b.pid()]/u.wall, u.cpu[b.pid()]*1000, *idleFor, u.endMB[b.pid()])
	}
	// Bursts: every 10 s each owner's chats get a burst of 20 messages in and
	// 5 out, spread over a second.
	r.resetIn()
	c, stop := r.collect()
	m = pstart(r.pids())
	var sentIn, sentOut int
	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		for _, p := range r.portals {
			wg.Add(1)
			go func(p *portal) {
				defer wg.Done()
				for i := 0; i < 20 / *chats; i++ {
					text, _ := stamp("bi")
					remoteSay(p, i%*remotes, text, 0)
					time.Sleep(time.Second / 20)
				}
				for i := 0; i < max(5 / *chats, 1); i++ {
					text, k := stamp("bo")
					try("POST", *base+"/v1/conversations/"+p.conv+"/messages", p.members[0].tok, "", map[string]any{"txn": k, "type": "msg.text", "body": map[string]string{"text": text}}, nil)
				}
			}(p)
			sentIn += 20 / *chats
			sentOut += max(5 / *chats, 1)
		}
		wg.Wait()
		time.Sleep(9 * time.Second)
	}
	u = m.done()
	stop()
	r.mu.Lock()
	got := map[string]int64{}
	for k, v := range r.byNet {
		got[k] = v
	}
	lat := slices.Clone(r.lat)
	r.mu.Unlock()
	var olat []time.Duration
	for _, f := range c.got {
		olat = append(olat, f.lat)
		got[f.net]++
	}
	fmt.Printf("RESULT %s bridge-owners bursts (3 rounds over %.0f s): in %d sent, %d delivered, latency %s | out %d sent, %d reached, latency %s | %s\n",
		*tag, u.wall, sentIn, len(r.ids), durPct(lat), sentOut, len(c.seen), durPct(olat), r.cpuLine(u, got))
}

// mixed: the ordinary send and fan-out scenarios while bridges carry
// traffic both ways.
func (r *rig) mixed() {
	done := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(2)
	c, stop := r.collect()
	r.resetIn()
	m := pstart(r.pids())
	long := 2**dur + 30*time.Second // covers both household scenarios and their setup
	var sentIn, sentOut int64
	go func() {
		defer bg.Done()
		for _, n := range r.inbound(long, 0) {
			sentIn += int64(n)
		}
	}()
	go func() {
		defer bg.Done()
		for _, n := range r.outbound(long, 0) {
			sentOut += int64(n)
		}
	}()
	go func() {
		sendScenario()
		fanoutScenario()
		close(done)
	}()
	<-done
	u := m.done()
	bg.Wait()
	// Then the bridges' backlog drains, with homewren to themselves.
	t0 := time.Now()
	drain(r.unique, sentIn, 15*time.Second, 180*time.Second)
	drain(func() int64 { c.mu.Lock(); defer c.mu.Unlock(); return int64(len(c.seen)) }, sentOut, 15*time.Second, 180*time.Second)
	drained := time.Since(t0)
	stop()
	r.mu.Lock()
	lat, n := slices.Clone(r.lat), len(r.ids)
	r.mu.Unlock()
	var olat []time.Duration
	for _, f := range c.got {
		olat = append(olat, f.lat)
	}
	fmt.Printf("RESULT %s bridge-mixed background: bridges in %d sent, %d delivered, latency %s | out %d sent, %d reached, latency %s | backlog drained %.1f s after | during the household scenarios: %s\n",
		*tag, sentIn, n, durPct(lat), sentOut, len(c.seen), durPct(olat), drained.Seconds(), r.cpuLine(u, nil))
}

// recovery: kill -9 one bridge under load, restart it, and check every
// message arrived exactly once both ways.
func (r *rig) recovery() {
	var victim *bproc
	for _, b := range r.procs {
		if b.net == *killNet {
			victim = b
			break
		}
	}
	if victim == nil {
		panic("no " + *killNet + " bridge to kill")
	}
	r.resetIn()
	c, stop := r.collect()
	type span struct{ from, to time.Time }
	var down span
	sentK := map[string]time.Time{} // k → when it was sent
	var smu sync.Mutex
	note := func(k string) {
		smu.Lock()
		sentK[k] = time.Now()
		smu.Unlock()
	}
	var wg sync.WaitGroup
	ps := r.portalsOf(*killNet)
	wg.Add(2)
	go func() {
		defer wg.Done()
		pace(*rate, *dur, func(i int) {
			p := ps[i%len(ps)]
			text, k := stamp("ri")
			note(k)
			remoteSay(p, (i/len(ps))%*remotes, text, 0)
		})
	}()
	go func() {
		defer wg.Done()
		pace(*rate, *dur, func(i int) {
			p := ps[i%len(ps)]
			u := p.members[(i/len(ps))%len(p.members)]
			text, k := stamp("ro")
			note(k)
			try("POST", *base+"/v1/conversations/"+p.conv+"/messages", u.tok, "", map[string]any{"txn": k, "type": "msg.text", "body": map[string]string{"text": text}}, nil)
		})
	}()
	time.Sleep(*dur / 3)
	down.from = time.Now()
	victim.kill9()
	time.Sleep(*downFor)
	down.to = time.Now()
	victim.start()
	wg.Wait()
	var wantIn, wantOut int
	smu.Lock()
	for k := range sentK {
		if strings.HasPrefix(k, "ri") {
			wantIn++
		} else {
			wantOut++
		}
	}
	smu.Unlock()
	drain(func() int64 { return r.unique() }, int64(wantIn), 15*time.Second, 180*time.Second)
	drain(func() int64 { c.mu.Lock(); defer c.mu.Unlock(); return int64(len(c.seen)) }, int64(wantOut), 15*time.Second, 180*time.Second)
	stop()

	// Inbound, from the household's history (authoritative): each k once.
	inCount := map[string]int{}
	for _, p := range ps {
		before := 0
		for {
			var h struct {
				Messages []struct {
					N    int
					Body struct{ Text string }
				}
				More bool
			}
			q := "?limit=200"
			if before > 0 {
				q += "&before=" + strconv.Itoa(before)
			}
			must(try("GET", *base+"/v1/conversations/"+p.conv+"/messages"+q, p.members[0].tok, "", nil, &h))
			for _, m := range h.Messages {
				if mm := tk.FindStringSubmatch(m.Body.Text); mm != nil && strings.HasPrefix(mm[2], "ri") {
					inCount[mm[2]]++
				}
				if before == 0 || m.N < before {
					before = m.N
				}
			}
			if !h.More || len(h.Messages) == 0 {
				break
			}
		}
	}
	// Outbound, from the fake network's own record.
	outCount := map[string]int{}
	if *killNet == "discord" {
		for _, p := range ps {
			var msgs []struct{ Content string }
			must(try("GET", fmt.Sprintf("%s/fakes/%d/messages?channel=%s", *fakeDiscord, p.fake, p.remote), "", "", nil, &msgs))
			for _, m := range msgs {
				if mm := tk.FindStringSubmatch(m.Content); mm != nil && strings.HasPrefix(mm[2], "ro") {
					outCount[mm[2]]++
				}
			}
		}
	} else {
		for _, p := range ps {
			var msgs []struct{ Body string }
			must(try("GET", *fakeHS+"/messages?room="+url.QueryEscape(p.remote), "", "", nil, &msgs))
			for _, m := range msgs {
				if mm := tk.FindStringSubmatch(m.Body); mm != nil && strings.HasPrefix(mm[2], "ro") {
					outCount[mm[2]]++
				}
			}
		}
	}
	var lostIn, dupIn, lostOut, dupOut, lostInDown int
	var catchIn, catchOut time.Time
	smu.Lock()
	r.mu.Lock()
	c.mu.Lock()
	outAt := map[string]time.Time{}
	for _, f := range c.got {
		if _, ok := outAt[f.k]; !ok {
			outAt[f.k] = f.at
		}
	}
	for k, at := range sentK {
		inDown := !at.Before(down.from) && at.Before(down.to)
		if strings.HasPrefix(k, "ri") {
			switch inCount[k] {
			case 0:
				lostIn++
				if inDown {
					lostInDown++
				}
			case 1:
			default:
				dupIn++
			}
			if inDown && r.first[k].After(catchIn) {
				catchIn = r.first[k]
			}
		} else {
			switch outCount[k] {
			case 0:
				lostOut++
			case 1:
			default:
				dupOut++
			}
			if inDown && outAt[k].After(catchOut) {
				catchOut = outAt[k]
			}
		}
	}
	c.mu.Unlock()
	r.mu.Unlock()
	smu.Unlock()
	ct := func(t time.Time) string {
		if t.IsZero() {
			return "n/a"
		}
		return fmt.Sprintf("%.2f s", t.Sub(down.to).Seconds())
	}
	fmt.Printf("RESULT %s bridge-recovery %s killed for %s at %.1f s: in %d sent, %d lost (%d of them sent while down), %d duplicated, caught up %s after restart | out %d sent, %d lost, %d duplicated, caught up %s after restart\n",
		*tag, *killNet, *downFor, (*dur / 3).Seconds(), wantIn, lostIn, lostInDown, dupIn, ct(catchIn), wantOut, lostOut, dupOut, ct(catchOut))
}
