// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"log"
	"net/http"
	"time"

	"homewren/internal/herr"
	"homewren/internal/safe"
	"homewren/internal/store"
)

// Send later (spec §7.1): the endpoints, and the loop that sends what is due.

type laterReq struct {
	At time.Time `json:"at"`
	store.SendInput
}

func (s *Server) addLater(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var in laterReq
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	l, created, err := s.st.AddLater(r.Context(), p.User, p.DeviceID, r.PathValue("id"), in.At, &in.SendInput)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.laterChanged(p.User.ID)
	}
	writeJSON(w, status, l)
}

func (s *Server) listLater(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.LaterOf(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"later": l})
}

func (s *Server) changeLater(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var in struct {
		At   *time.Time  `json:"at"`
		Body *store.Body `json:"body"`
	}
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	l, err := s.st.ChangeLater(r.Context(), p.User, r.PathValue("id"), in.At, in.Body)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.laterChanged(p.User.ID)
	writeJSON(w, 200, l)
}

func (s *Server) cancelLater(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if err := s.st.CancelLater(r.Context(), p.User, r.PathValue("id")); err != nil {
		herr.Write(w, err)
		return
	}
	s.laterChanged(p.User.ID)
	w.WriteHeader(http.StatusNoContent)
}

// laterChanged wakes the author's devices, and the loop: what is due next may be another.
func (s *Server) laterChanged(userID string) {
	s.hub.Wake(userID)
	s.wakeLater()
}

func (s *Server) wakeLater() {
	select {
	case s.laterWake <- struct{}{}:
	default:
	}
}

const (
	laterPoll    = 30 * time.Second // at the latest, in case the clock was set
	laterTimeout = 2 * time.Minute  // for one message, files to another server included
	laterAtOnce  = 4                // conversations sent to at the same time
)

// RunLater sends messages when their time comes, until ctx is done. One loop
// per database.
func (s *Server) RunLater(ctx context.Context) {
	first, forgot := true, time.Time{}
	for {
		if first {
			if err := s.st.StartLater(ctx); err != nil {
				log.Printf("send later: %v", err)
			} else {
				first = false
			}
		}
		if !first {
			s.sendDue(ctx)
		}
		if time.Since(forgot) > time.Hour {
			forgot = time.Now()
			if err := s.st.ForgetLater(ctx); err != nil && ctx.Err() == nil {
				log.Printf("send later: %v", err)
			}
		}
		wait := laterPoll
		if at, ok, err := s.st.NextLater(ctx); err != nil && ctx.Err() == nil {
			log.Printf("send later: %v", err)
		} else if ok {
			wait = min(max(time.Until(at), 50*time.Millisecond), laterPoll)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.laterWake:
		case <-time.After(wait):
		}
	}
}

// sendDue starts sending what is due: each conversation's in order, and
// conversations side by side, so a server that doesn't answer holds up only
// its own.
func (s *Server) sendDue(ctx context.Context) {
	jobs, err := s.st.DueLater(ctx, 50)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("send later: %v", err)
		}
		return
	}
	byConv := map[string][]store.LaterJob{}
	for _, j := range jobs {
		byConv[j.Conv] = append(byConv[j.Conv], j)
	}
	for _, list := range byConv {
		go func() {
			s.laterSlots <- struct{}{}
			defer func() { <-s.laterSlots }()
			for _, j := range list {
				s.sendLater(j)
			}
		}()
	}
}

// sendLater sends one message and records how it went. Not on the loop's
// context: a send that has begun is finished.
func (s *Server) sendLater(j store.LaterJob) {
	ctx, cancel := context.WithTimeout(context.Background(), laterTimeout)
	defer cancel()
	var err error = herr.New(herr.Internal, "internal error")
	if late := time.Since(j.At); late > store.LaterStale {
		err = herr.Forbiddenf("It couldn't be sent within a day of its time.")
	} else {
		safe.Run("send later", func() { err = s.sendAs(ctx, j) })
	}
	why, again := "", (*time.Time)(nil)
	if err != nil {
		why, again = laterError(err, j.Tries)
	}
	rctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if e := herr.As(err); e != nil && e.Code == store.CodeQuiet {
		err = s.st.LaterQuiet(rctx, j)
	} else {
		err = s.st.LaterDone(rctx, j, why, again)
	}
	if err != nil {
		log.Printf("send later: %s: %v", j.ID, err) // it stays "sending" until the next start, which finds the message by its txn
	}
	s.laterChanged(j.User.ID)
}

func (s *Server) sendAs(ctx context.Context, j store.LaterJob) error {
	host, _, err := s.st.ConvHost(ctx, j.Conv)
	if err != nil {
		return err
	}
	// A child's quiet hours count when it is sent, not when it was written.
	if err := s.st.CheckQuiet(ctx, j.User.ID, j.Conv); err != nil {
		return err
	}
	now := time.Now().UTC()
	j.Input.Sent = &now
	if host != nil {
		if s.fed == nil {
			return s.fedOff()
		}
		_, _, err := s.sendToHost(ctx, j.User, j.DeviceID, *host, j.Conv, j.Input)
		return err
	}
	m, created, _, err := s.st.Send(ctx, j.User, j.DeviceID, j.Conv, j.Input)
	if err == nil && created {
		s.notify(ctx, j.Conv)
		s.queueMsgPush(j.Conv, m.ID, j.User.ID, m.N)
	}
	return err
}

// laterError is what the author reads, and when to try again: a refusal is
// final, anything that may pass isn't.
func laterError(err error, tries int) (string, *time.Time) {
	e := herr.As(err)
	if e == nil {
		log.Printf("send later: %v", err)
		e = herr.New(herr.Internal, "Something went wrong on the server.")
	}
	status := e.HTTP
	if status == 0 {
		status = herr.Status(e.Code)
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		at := time.Now().Add(min(time.Minute<<min(tries-1, 4), 15*time.Minute))
		return e.Message, &at
	}
	if e.Code == herr.NotFound {
		return "You're not in this chat any more.", nil
	}
	return e.Message, nil
}
