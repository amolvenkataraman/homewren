// SPDX-License-Identifier: AGPL-3.0-or-later

// calllab: browsers in a call through internal/sfu, each behind its own UDP
// proxy that can lose, delay and slow packets. Peer 1 has the bad link, both
// ways. See README.md.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/sfu"
)

//go:embed page.html
var page []byte

// who joins; an app that can send a small copy of its camera, where this
// version of the server knows of that.
func who(id string) sfu.Who {
	w := sfu.Who{Device: "d" + id, User: "u" + id, Addr: id}
	if f := reflect.ValueOf(&w).Elem().FieldByName("Small"); f.IsValid() {
		f.SetBool(true)
	}
	return w
}

type sink struct{ c chan []byte }

func (s sink) Send(b []byte) bool {
	select {
	case s.c <- b:
		return true
	default:
		return false
	}
}

// link: one direction. loss prob, rate bits/s (0 = none), delay, queue limit.
type link struct {
	mu               sync.Mutex
	loss             float64
	burst            float64 // mean burst length in packets (1 = independent)
	bad              bool
	rate             float64
	delay            time.Duration
	qmax             time.Duration
	next             time.Time
	in, lost, queued int
	bytes            int
	r                *rand.Rand
	q                chan item
	once             sync.Once
}

func (l *link) send(b []byte, f func([]byte)) {
	l.mu.Lock()
	now := time.Now()
	l.in++
	if l.loss > 0 {
		if l.burst <= 1 {
			l.bad = l.r.Float64() < l.loss
		} else if l.bad {
			l.bad = l.r.Float64() >= 1/l.burst
		} else {
			l.bad = l.r.Float64() < l.loss/(1-l.loss)/l.burst
		}
		if l.bad {
			l.lost++
			l.mu.Unlock()
			return
		}
	}
	at := now
	if l.rate > 0 {
		if l.next.Before(now) {
			l.next = now
		}
		if l.next.Sub(now) > l.qmax {
			l.queued++
			l.mu.Unlock()
			return
		}
		l.next = l.next.Add(time.Duration(float64(len(b)+28) * 8 / l.rate * 1e9))
		at = l.next
	}
	l.bytes += len(b)
	at = at.Add(l.delay)
	l.mu.Unlock()
	c := append([]byte(nil), b...)
	l.once.Do(func() {
		l.q = make(chan item, 20000)
		go func() {
			for it := range l.q { // in order
				time.Sleep(time.Until(it.at))
				it.f(it.b)
			}
		}()
	})
	l.q <- item{at, c, f}
}

type item struct {
	at time.Time
	b  []byte
	f  func([]byte)
}

func proxy(port int, up, down *link, sfuAddr *net.UDPAddr) {
	front, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	backs := map[string]*net.UDPConn{}
	buf := make([]byte, 2000)
	for {
		n, from, err := front.ReadFromUDP(buf)
		if err != nil {
			return
		}
		mu.Lock()
		b := backs[from.String()]
		if b == nil {
			b, _ = net.DialUDP("udp4", nil, sfuAddr)
			backs[from.String()] = b
			go func(b *net.UDPConn, from *net.UDPAddr) {
				rb := make([]byte, 2000)
				for {
					n, err := b.Read(rb)
					if err != nil {
						return
					}
					down.send(rb[:n], func(p []byte) { front.WriteToUDP(p, from) })
				}
			}(b, from)
		}
		mu.Unlock()
		up.send(buf[:n], func(p []byte) { b.Write(p) })
	}
}

func main() {
	loss := flag.Float64("loss", 0, "fraction of packets lost on peer 1's link, each way")
	burst := flag.Float64("burst", 1, "mean length of a loss, in packets")
	rate := flag.Float64("rate", 0, "bits per second of peer 1's link, each way (0: no limit)")
	delay := flag.Duration("delay", 40*time.Millisecond, "one way")
	n := flag.Int("n", 2, "peers")
	port := flag.Int("port", 18700, "")
	seed := flag.Int64("seed", 1, "of the losses")
	flag.Parse()
	s, err := sfu.New(sfu.Config{UDP: fmt.Sprintf("127.0.0.1:%d", *port), IPs: []string{"127.0.0.1"}}, func(string) {})
	if err != nil {
		log.Fatal(err)
	}
	var links [][2]*link
	mk := func(bad bool) *link {
		l := &link{r: rand.New(rand.NewSource(*seed*100 + int64(len(links)))), delay: 10 * time.Millisecond, qmax: 300 * time.Millisecond, burst: 1}
		if bad {
			l.loss, l.rate, l.delay, l.burst = *loss, *rate, *delay, *burst
		}
		return l
	}
	sa := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: *port}
	for i := 0; i < *n; i++ { // peer 1 is behind the bad link
		u, d := mk(i == 1), mk(i == 1)
		links = append(links, [2]*link{u, d})
		go proxy(*port+1+i, u, d, sa)
	}
	var done sync.WaitGroup
	done.Add(*n)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { w.Write(page) })
	http.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fmt.Printf("%s\n", b)
		done.Done()
	})
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(1 << 20)
		id := r.URL.Query().Get("id")
		sk := sink{make(chan []byte, 100)}
		go func() {
			for b := range sk.c {
				c.Write(context.Background(), websocket.MessageText, b)
			}
		}()
		sid := "session-" + id
		if err := s.Join("c1", who(id), sid, sk); err != nil {
			log.Print(err)
		}
		s.Mute("c1", "d"+id, sid, true, true, false)
		for {
			_, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var m struct{ SDP string }
			json.Unmarshal(b, &m)
			if err := s.Answer("c1", "d"+id, sid, m.SDP); err != nil {
				log.Print(err)
			}
		}
	})
	go func() { log.Fatal(http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", *port+50), nil)) }()
	done.Wait()
	for i, l := range links {
		if i == 1 {
			fmt.Printf(`{"link":{"up":{"in":%d,"lost":%d,"dropped":%d,"kB":%d},"down":{"in":%d,"lost":%d,"dropped":%d,"kB":%d}}}`+"\n",
				l[0].in, l[0].lost, l[0].queued, l[0].bytes/1000, l[1].in, l[1].lost, l[1].queued, l[1].bytes/1000)
		}
	}
	os.Exit(0)
}
