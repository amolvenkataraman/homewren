// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"reflect"
	"sync"
	"time"

	"homewren/internal/safe"
)

// Want is a bridge homewren wants running in the worker.
type Want struct {
	Bridge  string
	Owner   string
	Scope   Scope
	Catchup Catchup
	Account *Account // nil: not logged in, so nothing runs
}

// Source is homewren's side: which bridges should run, their tokens, and what
// to do with what the worker reports.
type Source interface {
	// Wants lists the network's bridges that should run now: built in,
	// the network on for their owner, not paused, logged in.
	Wants(ctx context.Context, net string) ([]Want, error)
	// Token mints a fresh bridge token for a bridge's existing device.
	Token(ctx context.Context, bridgeID string) (string, error)
	// State hears a bridge's state from the worker.
	State(bridgeID, state, note string)
}

// Config configures a Host.
type Config struct {
	Net    string
	Exe    string   // homewren's own binary (os.Executable)
	Args   []string // default: bridge-worker <net>
	Env    []string // extra environment (tests)
	Socket string   // homewren's private API socket
	DB     func(ctx context.Context) (DBAccess, error)
	// AccountDB prepares one bridge's own part of the worker's database
	// before the worker starts it or logs it in (PrepareAccount).
	AccountDB   func(ctx context.Context, acc DBAccess, bridgeID string) error
	TestMode    bool
	SyncTimeout time.Duration
	MemLimit    string // GOMEMLIMIT for the worker (default 512MiB)
	Log         *slog.Logger
	// Crash-loop rule: after CrashMax unexpected exits within CrashWindow
	// the worker pauses until an admin restarts it.
	CrashMax    int
	CrashWindow time.Duration
	BackoffMin  time.Duration
	BackoffMax  time.Duration
}

// Worker states.
const (
	WorkerIdle     = "idle"     // nobody needs it: not running
	WorkerStarting = "starting" // starting or restarting
	WorkerRunning  = "running"
	WorkerPaused   = "paused" // crash loop: waits for an admin
)

// Status is the worker's state, for admins.
type Status struct {
	State    string    `json:"state"`
	Restarts int       `json:"restarts"`
	Note     string    `json:"note,omitempty"`
	Since    time.Time `json:"since"`
	Crypto   string    `json:"crypto,omitempty"`
	PID      int       `json:"-"`
}

// Host runs and supervises one network's worker.
type Host struct {
	cfg Config
	src Source
	log *slog.Logger

	kick    chan struct{}
	restart chan struct{}

	mint sync.Mutex // one bridge token is minted at a time: a new one ends the last

	mu       sync.Mutex
	acc      DBAccess // the current worker's
	st       Status
	conn     *Conn
	running  map[string]Want   // bridges started in the current worker
	tokens   map[string]string // their tokens
	states   map[string][2]string
	pending  map[string]chan *Msg
	calls    int // calls waiting for a worker
	crashes  []time.Time
	gen      int
	procDone chan struct{}
}

// New makes a Host. Run starts it.
func New(cfg Config, src Source) *Host {
	if len(cfg.Args) == 0 {
		cfg.Args = []string{"bridge-worker", cfg.Net}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.MemLimit == "" {
		cfg.MemLimit = "512MiB"
	}
	if cfg.CrashMax == 0 {
		cfg.CrashMax = 5
	}
	if cfg.CrashWindow == 0 {
		cfg.CrashWindow = 10 * time.Minute
	}
	if cfg.BackoffMin == 0 {
		cfg.BackoffMin = time.Second
	}
	if cfg.BackoffMax == 0 {
		cfg.BackoffMax = time.Minute
	}
	if cfg.SyncTimeout == 0 {
		cfg.SyncTimeout = 30 * time.Second
	}
	return &Host{cfg: cfg, src: src, log: cfg.Log.With("bridge_worker", cfg.Net),
		kick: make(chan struct{}, 1), restart: make(chan struct{}, 1),
		st:      Status{State: WorkerIdle, Since: time.Now()},
		running: map[string]Want{}, tokens: map[string]string{}, states: map[string][2]string{}, pending: map[string]chan *Msg{}}
}

// Kick asks the host to compare what runs with what homewren wants.
func (h *Host) Kick() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// Restart clears a crash-loop pause (an admin asked) and restarts the worker.
func (h *Host) Restart() {
	h.mu.Lock()
	h.crashes = nil
	if h.st.State == WorkerPaused {
		h.setState(WorkerIdle, "")
	}
	h.mu.Unlock()
	select {
	case h.restart <- struct{}{}:
	default:
	}
	h.Kick()
}

// Status returns the worker's state.
func (h *Host) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.st
}

// BridgeState returns a bridge's last reported state and note.
func (h *Host) BridgeState(id string) (string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.running[id]; !ok {
		if s, ok := h.states[id]; ok && s[0] == "error" {
			return s[0], s[1]
		}
		return "", ""
	}
	s := h.states[id]
	if s[0] == "" {
		return "starting", ""
	}
	return s[0], s[1]
}

func (h *Host) setState(state, note string) {
	if h.st.State != state || h.st.Note != note {
		h.st.State, h.st.Note, h.st.Since = state, note, time.Now()
	}
}

// Run supervises the worker until ctx ends.
func (h *Host) Run(ctx context.Context) {
	backoff := h.cfg.BackoffMin
	for ctx.Err() == nil {
		wants, err := h.src.Wants(ctx, h.cfg.Net)
		if err != nil {
			h.log.Warn("listing built-in bridges failed", "err", err)
		}
		h.mu.Lock()
		need := hasAccount(wants) || h.calls > 0
		paused := h.st.State == WorkerPaused
		h.mu.Unlock()
		if !need || paused {
			wait := time.Minute
			if err != nil {
				wait = 5 * time.Second // the database is away for a moment: look again soon
			}
			select {
			case <-ctx.Done():
				return
			case <-h.kick:
			case <-h.restart:
			case <-time.After(wait):
			}
			continue
		}
		start := time.Now()
		clean := h.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if clean {
			backoff = h.cfg.BackoffMin
			continue
		}
		h.mu.Lock()
		h.st.Restarts++
		now := time.Now()
		h.crashes = append(h.crashes, now)
		for len(h.crashes) > 0 && now.Sub(h.crashes[0]) > h.cfg.CrashWindow {
			h.crashes = h.crashes[1:]
		}
		if len(h.crashes) >= h.cfg.CrashMax {
			h.setState(WorkerPaused, fmt.Sprintf("The %s worker stopped unexpectedly %d times in %s, so it is paused. Check homewren's log, then restart it in Settings › Bridges.",
				h.cfg.Net, len(h.crashes), h.cfg.CrashWindow))
			h.log.Error("bridge worker in a crash loop; paused until an admin restarts it", "crashes", len(h.crashes))
			for id := range h.states {
				h.states[id] = [2]string{"error", "The bridge worker is paused after repeated crashes."}
			}
			h.mu.Unlock()
			continue
		}
		h.setState(WorkerStarting, "restarting after an unexpected stop")
		h.mu.Unlock()
		if time.Since(start) > 2*h.cfg.BackoffMax {
			backoff = h.cfg.BackoffMin
		}
		h.log.Warn("bridge worker stopped unexpectedly; restarting", "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		case <-h.restart:
		}
		backoff = min(backoff*2, h.cfg.BackoffMax)
	}
}

func hasAccount(ws []Want) bool {
	for _, w := range ws {
		if w.Account != nil {
			return true
		}
	}
	return false
}

// runOnce starts the worker and serves it until it exits. It reports
// whether the exit was clean (asked for, or nobody needed the worker).
func (h *Host) runOnce(ctx context.Context) (clean bool) {
	h.mu.Lock()
	h.setState(WorkerStarting, h.st.Note)
	h.gen++
	h.mu.Unlock()
	acc, err := h.cfg.DB(ctx)
	if err != nil {
		h.log.Error("preparing the worker's database access failed", "err", err)
		return false
	}
	if acc.Restricted {
		h.log.Info("bridge worker uses its own database role", "role", acc.Role)
	} else {
		h.log.Warn("bridge worker uses homewren's database user", "why", acc.Reason)
	}
	cmd := exec.Command(h.cfg.Exe, h.cfg.Args...)
	cmd.Env = h.env()
	setProcAttr(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return false
	}
	if err := cmd.Start(); err != nil {
		h.log.Error("starting the bridge worker failed", "err", err)
		return false
	}
	go h.forwardLog(stderr)
	conn := NewConn(stdout, stdin)
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	kill := func() {
		_ = cmd.Process.Kill()
		<-done
	}
	if err := conn.Send(&Msg{Type: "hello", APISocket: h.cfg.Socket, DBDSN: acc.DSN, TestMode: h.cfg.TestMode, SyncTimeout: int(h.cfg.SyncTimeout.Milliseconds())}); err != nil {
		kill()
		return false
	}
	ready := make(chan *Msg, 1)
	msgs := make(chan *Msg, 64)
	go func() {
		defer close(msgs)
		defer safe.Recover("bridge worker reader")
		for {
			m, err := conn.Recv()
			if err != nil {
				return
			}
			if m.Type == "ready" {
				select {
				case ready <- m:
				default:
				}
				continue
			}
			msgs <- m
		}
	}()
	select {
	case m := <-ready:
		if m.Crypto == "" {
			h.log.Error("the bridge worker started without end-to-end encryption; stopping it")
			kill()
			return false
		}
		h.mu.Lock()
		h.st.Crypto, h.st.PID = m.Crypto, cmd.Process.Pid
		h.conn = conn
		h.acc = acc
		h.running = map[string]Want{}
		h.tokens = map[string]string{}
		h.procDone = done
		h.setState(WorkerRunning, "")
		h.mu.Unlock()
		h.log.Info("bridge worker running", "pid", cmd.Process.Pid, "crypto", m.Crypto, "version", m.Version)
	case <-done:
		h.log.Error("the bridge worker exited during start-up", "err", waitErr)
		return false
	case <-time.After(60 * time.Second):
		h.log.Error("the bridge worker didn't start in time")
		kill()
		return false
	case <-ctx.Done():
		kill()
		return true
	}
	defer func() {
		h.mu.Lock()
		h.conn = nil
		h.running = map[string]Want{}
		h.tokens = map[string]string{}
		for id, ch := range h.pending {
			close(ch)
			delete(h.pending, id)
		}
		if h.st.State == WorkerRunning {
			h.setState(WorkerIdle, "")
		}
		h.st.PID = 0
		h.mu.Unlock()
	}()
	h.reconcile(ctx, conn)
	idleSince := time.Time{}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	stopping := false
	for {
		select {
		case <-ctx.Done():
			_ = stdin.Close() // the worker stops its bridges and exits
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				kill()
			}
			return true
		case <-h.restart:
			h.log.Info("restarting the bridge worker")
			_ = stdin.Close()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				kill()
			}
			return true
		case <-done:
			if stopping {
				return true
			}
			h.log.Error("the bridge worker exited", "err", waitErr)
			return false
		case m, ok := <-msgs:
			if !ok {
				msgs = nil // stdout closed; wait for the exit
				continue
			}
			h.handle(m)
		case <-h.kick:
			h.reconcile(ctx, conn)
		case <-tick.C:
			h.reconcile(ctx, conn)
		}
		h.mu.Lock()
		idle := len(h.running) == 0 && h.calls == 0 && len(h.pending) == 0
		h.mu.Unlock()
		switch {
		case !idle:
			idleSince = time.Time{}
		case idleSince.IsZero():
			idleSince = time.Now()
		case time.Since(idleSince) > time.Minute && !stopping:
			h.log.Info("no built-in bridge needs the worker; stopping it")
			stopping = true
			_ = stdin.Close()
		}
	}
}

func (h *Host) env() []string {
	env := []string{"GOMEMLIMIT=" + h.cfg.MemLimit, "HOMEWREN_BRIDGE_WORKER=1"}
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "TZ", "GODEBUG"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env, h.cfg.Env...)
}

func (h *Host) forwardLog(r io.Reader) {
	defer safe.Recover("bridge worker log")
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		h.log.Info(sc.Text())
	}
}

func (h *Host) handle(m *Msg) {
	switch m.Type {
	case "result":
		h.mu.Lock()
		ch := h.pending[m.ID]
		delete(h.pending, m.ID)
		again := m.Bridge != "" && (!m.OK || ch == nil)
		if again {
			// A login, logout or forget that failed, or whose caller stopped
			// waiting, may have stopped the bridge: what runs is no longer
			// known, so start it again if homewren still wants it. The worker
			// ignores a start it doesn't need.
			delete(h.running, m.Bridge)
		}
		h.mu.Unlock()
		if again {
			h.Kick()
		}
		if ch != nil {
			ch <- m
		}
	case "state":
		h.mu.Lock()
		h.states[m.Bridge] = [2]string{m.State, m.Note}
		h.mu.Unlock()
		h.src.State(m.Bridge, m.State, m.Note)
	}
}

// reconcile starts the bridges homewren wants and stops the others.
func (h *Host) reconcile(ctx context.Context, conn *Conn) {
	wants, err := h.src.Wants(ctx, h.cfg.Net)
	if err != nil {
		h.log.Warn("listing built-in bridges failed", "err", err)
		return
	}
	want := map[string]Want{}
	for _, w := range wants {
		if w.Account != nil {
			want[w.Bridge] = w
		}
	}
	h.mu.Lock()
	var stop []string
	for id := range h.running {
		if _, ok := want[id]; !ok {
			stop = append(stop, id)
		}
	}
	var start []Want
	for id, w := range want {
		if old, ok := h.running[id]; !ok || !reflect.DeepEqual(old, w) {
			start = append(start, w)
		}
	}
	h.mu.Unlock()
	for _, id := range stop {
		if err := conn.Send(&Msg{Type: "stop", Bridge: id}); err != nil {
			return
		}
		h.mu.Lock()
		delete(h.running, id)
		delete(h.tokens, id)
		h.states[id] = [2]string{"", ""}
		h.mu.Unlock()
	}
	for _, w := range start {
		tok, err := h.prepare(ctx, w.Bridge)
		if err != nil {
			h.log.Warn("starting a built-in bridge failed; trying again", "bridge", w.Bridge, "err", err)
			h.mu.Lock()
			h.states[w.Bridge] = [2]string{"error", "homewren couldn't start this bridge and keeps trying. An admin can see why in its log."}
			h.mu.Unlock()
			continue // the next round tries again
		}
		sc := w.Scope
		cu := w.Catchup
		if err := conn.Send(&Msg{Type: "start", Bridge: w.Bridge, Token: tok, Owner: w.Owner, Scope: &sc, Catchup: &cu, Account: w.Account}); err != nil {
			return
		}
		h.mu.Lock()
		h.running[w.Bridge] = w
		h.states[w.Bridge] = [2]string{"", ""}
		h.mu.Unlock()
	}
}

// prepare readies a bridge's database schemas and returns its token,
// minting one unless the current worker has one already.
func (h *Host) prepare(ctx context.Context, bridge string) (string, error) {
	h.mu.Lock()
	acc := h.acc
	h.mu.Unlock()
	if h.cfg.AccountDB != nil {
		if err := h.cfg.AccountDB(ctx, acc, bridge); err != nil {
			return "", err
		}
	}
	h.mint.Lock()
	defer h.mint.Unlock()
	h.mu.Lock()
	tok, gen := h.tokens[bridge], h.gen
	h.mu.Unlock()
	if tok != "" {
		return tok, nil
	}
	tok, err := h.src.Token(ctx, bridge)
	if err != nil {
		return "", fmt.Errorf("minting a bridge token: %w", err)
	}
	h.mu.Lock()
	if h.gen == gen {
		h.tokens[bridge] = tok
	}
	h.mu.Unlock()
	return tok, nil
}

// ErrWorkerDown is a call the worker couldn't answer.
var ErrWorkerDown = errors.New("the bridge worker isn't running")

// Call sends a request to the worker (starting it if needed) and waits for
// its result.
func (h *Host) Call(ctx context.Context, m *Msg) (*Msg, error) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	m.ID = hex.EncodeToString(b)
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.calls--
		h.mu.Unlock()
	}()
	h.Kick()
	var conn *Conn
	for {
		h.mu.Lock()
		conn = h.conn
		paused := h.st.State == WorkerPaused
		h.mu.Unlock()
		if conn != nil {
			break
		}
		if paused {
			return nil, fmt.Errorf("%w: it is paused after repeated crashes", ErrWorkerDown)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	ch := make(chan *Msg, 1)
	h.mu.Lock()
	h.pending[m.ID] = ch
	h.mu.Unlock()
	if m.Type == "login" && m.Token == "" {
		// The token of the bridge as it runs now, if it does: a new one
		// would end its feed.
		tok, err := h.prepare(ctx, m.Bridge)
		if err != nil {
			h.mu.Lock()
			delete(h.pending, m.ID)
			h.mu.Unlock()
			return nil, err
		}
		m.Token = tok
	}
	if err := conn.Send(m); err != nil {
		return nil, ErrWorkerDown
	}
	select {
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.pending, m.ID)
		h.mu.Unlock()
		return nil, ctx.Err()
	case r, ok := <-ch:
		if !ok {
			return nil, ErrWorkerDown
		}
		return r, nil
	}
}
