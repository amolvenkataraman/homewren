// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"time"

	"homewren/internal/speech"
	"homewren/internal/store"
)

// RunTranscripts writes down voicemails (spec §6.9), newest first, with the
// speech model in dir: only when the operator set one (HOMEWREN_SPEECH_MODEL).
// The worker process is there while there is something to do, and for a
// minute after. Start it once; it stops with ctx.
func (s *Server) RunTranscripts(ctx context.Context, exe, dir string) {
	var w *speech.Worker
	var idle time.Time
	defer func() {
		if w != nil {
			w.Stop()
		}
	}()
	failed := map[string]int{} // by message: how often the worker ended over it
	for {
		todo, err := s.st.VoicemailsToTranscribe(ctx, 10)
		if err != nil && ctx.Err() == nil {
			log.Printf("transcripts: %v", err)
		}
		more := len(todo) == 10
		for _, v := range todo {
			if w == nil {
				if w, err = speech.Start(ctx, exe, dir); err != nil {
					if ctx.Err() != nil {
						return
					}
					log.Printf("transcripts: %v", err)
					if errors.Is(err, speech.ErrBadModel) {
						log.Print("transcripts: off until homewren is started again")
						return
					}
					more = false
					break
				}
			}
			t, err := s.transcribe(w, v.File)
			if err != nil {
				w.Stop()
				w = nil
				if ctx.Err() != nil {
					return
				}
				log.Printf("transcripts: %s: %v", v.Message, err)
				if failed[v.Message]++; failed[v.Message] < 2 {
					break
				}
			}
			delete(failed, v.Message)
			conv, err := s.st.SetTranscript(ctx, v.Message, store.Transcript{Text: t.Text, Lang: t.Lang})
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("transcripts: %s: %v", v.Message, err)
				}
				more = false
				break
			}
			if conv != "" {
				s.notify(ctx, conv)
			}
			idle = time.Now()
		}
		if more {
			continue
		}
		if w != nil && time.Since(idle) > time.Minute {
			w.Stop()
			w = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// transcribe writes down one file. No text and no error: there was nothing
// this can read, or nobody spoke. An error is the worker's.
func (s *Server) transcribe(w *speech.Worker, file string) (speech.Text, error) {
	if file == "" {
		return speech.Text{}, nil
	}
	f, err := os.Open(s.disk.Path(file))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("transcripts: %v", err)
		}
		return speech.Text{}, nil
	}
	defer f.Close()
	pcm, err := speech.ReadWAV(f, speech.Longest)
	if err != nil {
		return speech.Text{}, nil
	}
	return w.Transcribe(pcm)
}
