// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"time"
)

// The model runs in a process of its own (homewren speech-worker <folder>), which
// is there only while there is something to write down: it takes hundreds of
// megabytes, and homewren must neither slow down nor end because of it. It gets
// samples on stdin (their number, then 16 bits each) and answers each job
// with a line of JSON on stdout, after a first one when it is ready.

type answer struct {
	Text  Text
	Error string
}

// Longest is how many samples of one message are written down: 15 minutes.
const Longest = 15 * 60 * Rate

// Work is the worker process.
func Work(dir string, in io.Reader, out io.Writer) error {
	debug.SetGCPercent(10) // nearly all of it is the model
	enc := json.NewEncoder(out)
	m, err := Load(dir)
	if err != nil {
		return enc.Encode(answer{Error: err.Error()})
	}
	debug.FreeOSMemory()
	m.Threads = max(1, runtime.NumCPU()/2)
	if err := enc.Encode(answer{}); err != nil {
		return err
	}
	r := bufio.NewReader(in)
	for {
		var n uint32
		if err := binary.Read(r, binary.LittleEndian, &n); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if n > Longest {
			return errors.New("too long")
		}
		raw := make([]byte, 2*n)
		if _, err := io.ReadFull(r, raw); err != nil {
			return err
		}
		pcm := make([]float32, n)
		for i := range pcm {
			pcm[i] = float32(int16(binary.LittleEndian.Uint16(raw[2*i:]))) / 32768
		}
		if err := enc.Encode(answer{Text: m.Transcribe(pcm)}); err != nil {
			return err
		}
	}
}

// Worker is a running worker process.
type Worker struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *json.Decoder
}

// ErrBadModel: the model can't be used; trying again won't help.
var ErrBadModel = errors.New("speech model")

// Start starts one, from homewren's own binary. It ends with ctx.
func Start(ctx context.Context, exe, dir string) (*Worker, error) {
	cmd := exec.CommandContext(ctx, exe, "speech-worker", dir)
	cmd.Env = []string{} // nothing of homewren's, such as the database's password
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := &Worker{cmd, in, json.NewDecoder(out)}
	a, err := w.answer(2 * time.Minute)
	if err != nil {
		w.Stop()
		return nil, err
	}
	if a.Error != "" {
		w.Stop()
		return nil, fmt.Errorf("%w: %s", ErrBadModel, a.Error)
	}
	return w, nil
}

// answer waits for the next one; a worker that takes too long is ended.
func (w *Worker) answer(most time.Duration) (a answer, err error) {
	t := time.AfterFunc(most, func() { _ = w.cmd.Process.Kill() })
	defer t.Stop()
	if err = w.out.Decode(&a); err != nil {
		err = fmt.Errorf("the speech worker ended: %w", err)
	}
	return
}

// Transcribe has the worker write down speech. After an error it is of no
// more use.
func (w *Worker) Transcribe(pcm []float32) (Text, error) {
	pcm = pcm[:min(len(pcm), Longest)]
	raw := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+2*len(pcm)), uint32(len(pcm)))
	for _, v := range pcm {
		raw = binary.LittleEndian.AppendUint16(raw, uint16(int16(math.Max(-32768, math.Min(32767, float64(v)*32768)))))
	}
	if _, err := w.in.Write(raw); err != nil {
		return Text{}, err
	}
	// Even a small computer needs less than ten times as long as it lasts,
	// and a part of it counts as 30 seconds.
	a, err := w.answer(10*time.Minute + 20*time.Duration(len(pcm))*time.Second/Rate)
	return a.Text, err
}

// Stop ends it, once it has done what it was given.
func (w *Worker) Stop() {
	_ = w.in.Close()
	t := time.AfterFunc(5*time.Second, func() { _ = w.cmd.Process.Kill() })
	defer t.Stop()
	_ = w.cmd.Wait()
}
