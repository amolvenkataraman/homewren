// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"homewren/internal/callrec"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Recording a call (spec §6.9). The order is the promise: ask every device
// in the call (internal/sfu waits for each one's confirmation), then write
// down that the call is recorded, and only then let sound through. The file
// grows on disk, so a crash keeps what there was (finishRecordings).

const (
	maxRecording  = 3 * time.Hour // about 43 MB
	minFreeDisk   = 500 << 20     // a full disk would stop Postgres: stop recording long before
	minRecordRoom = 1 << 20       // of the starter's quota: four minutes

	// Each start sounds a tone on every device in the call.
	recordBurst  = 3
	recordRefill = time.Minute
)

// recordings are the ones in progress in this process, by id.
type recordings struct {
	mu   sync.Mutex
	live map[string]*liveRecording
}

type liveRecording struct {
	file *os.File
	rec  *callrec.Recorder
}

func (r *recordings) put(id string, l *liveRecording) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live == nil {
		r.live = map[string]*liveRecording{}
	}
	r.live[id] = l
}

func (r *recordings) take(id string) *liveRecording {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.live[id]
	delete(r.live, id)
	return l
}

func (r *recordings) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id] != nil
}

// recordRoom is how many bytes a recording by this person may take (0: no limit).
func (s *Server) recordRoom(ctx context.Context, userID string) (int64, error) {
	if free, ok := diskFree(s.cfg.DataDir); ok && free < 2*minFreeDisk {
		return 0, herr.New(herr.UploadQuota, "The server's disk is too full to record a call.")
	}
	q := s.cfg.UploadQuota
	if q <= 0 {
		return 0, nil
	}
	used, _, err := s.st.UploadUsage(ctx, userID, "")
	if err != nil {
		return 0, err
	}
	if q-used < minRecordRoom {
		return 0, herr.New(herr.UploadQuota, "A recording counts towards your files, and there's no room for it. Delete some, or ask the admin.")
	}
	return q - used, nil
}

// POST /v1/calls/{id}/recording answers once the call is being recorded:
// everyone in it was told, and their devices said so.
func (s *Server) startRecording(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	c, err := s.record(r.Context(), r.PathValue("id"), principal(r).User, principal(r).DeviceID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) record(ctx context.Context, callID string, me store.User, device string) (*store.Call, error) {
	if err := s.st.MayRecordCall(ctx, me, callID); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.media.Sessions(callID), func(w sfu.Who) bool { return w.Device == device })
	if i < 0 {
		return nil, herr.BadRequestf("a call is recorded from a device that is in it")
	}
	room, err := s.recordRoom(ctx, me.ID)
	if err != nil {
		return nil, err
	}
	if !s.recordLimit.Allow(me.ID) {
		return nil, &herr.Error{Code: herr.RateLimited, Message: "You've started recordings too often. Wait a minute.", RetryAfter: int(recordRefill.Seconds())}
	}
	by, id, since := s.media.Sessions(callID)[i].Addr, ids.New(ids.Recording), time.Now().UTC().Truncate(time.Millisecond)
	if err := s.media.AskRecording(ctx, callID, sfu.Recording{ID: id, By: by, Since: since}); err != nil {
		return nil, recordingError(err)
	}
	// From here on the person's app may go: everyone was told, so carry on.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	fail := func(err error) (*store.Call, error) {
		s.media.StopRecording(callID, id, sfu.RecFailed, "")
		return nil, err
	}
	f, err := os.OpenFile(s.disk.RecordingPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fail(err)
	}
	rec, err := callrec.New(f, callrec.Options{MaxLength: maxRecording, MaxBytes: room,
		DiskOK: func() bool {
			free, ok := diskFree(s.cfg.DataDir)
			return !ok || free >= minFreeDisk
		},
		OnLimit: func(reason string) { s.media.StopRecording(callID, id, reason, "") }})
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return fail(err)
	}
	s.recs.put(id, &liveRecording{file: f, rec: rec})
	res, err := s.st.BeginRecording(ctx, me, device, callID, id, since)
	if err != nil {
		if s.recs.take(id) != nil { // not ended by someone meanwhile
			rec.Stop()
			f.Close()
			os.Remove(f.Name())
		}
		return fail(err)
	}
	s.afterCall(ctx, res, nil)
	err = s.media.BeginRecording(callID, id, rec)
	if err != nil { // the call ended this moment, or the file can't be written
		s.media.StopRecording(callID, id, sfu.RecFailed, "")
		s.recordingEnded(callID, id, sfu.RecFailed, "")
		return nil, herr.New(herr.ConflictCall, "The call ended before it could be recorded.")
	}
	return res.Call, nil
}

func recordingError(err error) error {
	var r *sfu.RecordingRefused
	switch {
	case errors.Is(err, sfu.ErrRecording):
		return herr.New(herr.ConflictCall, "This call is already being recorded.")
	case errors.Is(err, sfu.ErrNoSession):
		return herr.BadRequestf("a call is recorded from a device that is in it")
	case !errors.As(err, &r):
		return err
	}
	msg := "The recording was stopped before it started."
	switch r.Reason {
	case sfu.RecUnsupported:
		msg = "Not recorded: an app " + r.Who + " uses can't say that a call is recorded. It needs an update."
	case sfu.RecUnconfirmed:
		msg = "Not recorded: " + r.Who + " may not have been told. Try again."
	case sfu.RecServer:
		msg = "Not recorded: " + r.Who + " is on another server, and calls between servers can't be recorded yet."
	case sfu.RecCodec:
		msg = "This phone call uses a sound format that can't be recorded."
	}
	return herr.New(herr.ConflictCall, msg)
}

// DELETE /v1/calls/{id}/recording: anyone in the call stops it.
func (s *Server) stopRecording(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	id, me := r.PathValue("id"), principal(r).User.ID
	i := slices.IndexFunc(s.media.Sessions(id), func(w sfu.Who) bool { return w.User == me && !w.Carrier })
	if i < 0 {
		herr.Write(w, herr.NotFoundf("no such call, or you aren't in it"))
		return
	}
	s.media.StopRecording(id, "", sfu.RecStopped, s.media.Sessions(id)[i].Addr)
	w.WriteHeader(http.StatusNoContent)
}

// recordingHeard: these people had a confirmed session while it was recorded.
func (s *Server) recordingHeard(_, id string, users []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.st.RecordingHeard(ctx, id, users); err != nil {
		log.Printf("calls: who recording %s is for: %v", id, err)
	}
}

// recordingEnded: the media server ended a recording, for whatever reason.
func (s *Server) recordingEnded(callID, id, reason, _ string) {
	l := s.recs.take(id)
	if l == nil {
		return
	}
	length, later := l.rec.Stop(), false
	if err := l.file.Close(); err != nil {
		log.Printf("calls: recording %s: %v", id, err)
	}
	if l.rec.Failed() { // the end of the file may be anything
		var err error
		if length, err = callrec.Recover(s.disk.RecordingPath(id)); err != nil && !errors.Is(err, callrec.ErrEmpty) {
			log.Printf("calls: recording %s broke off: %v", id, err)
			later = true // the next start tries again
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if res, err := s.st.RecordingOver(ctx, callID, id); err == nil {
		s.afterCall(ctx, res, nil)
	} else if e := herr.As(err); e == nil || e.Code != herr.NotFound {
		log.Printf("calls: recording %s of %s (%s): %v", id, callID, reason, err)
	}
	if !later {
		s.keepRecording(ctx, id, length)
	}
}

// keepRecording puts a finished file in the chat. When that fails the file
// stays, and the next start tries again.
func (s *Server) keepRecording(ctx context.Context, id string, length time.Duration) {
	path := s.disk.RecordingPath(id)
	err := func() error {
		if length <= 0 {
			return s.st.DropRecording(ctx, id)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := s.disk.Save(f, "audio/ogg", math.MaxInt64-1)
		if err != nil {
			return err
		}
		p, err := s.st.PostRecording(ctx, id, info, length)
		if e := herr.As(err); e != nil && e.Code == herr.NotFound { // the chat is gone
			s.dropUnrecorded(ctx, info.ID)
			return nil
		}
		s.disk.Keep(info.ID)
		if err != nil {
			return err
		}
		s.notify(ctx, p.Conv)
		s.queueMsgPush(p.Conv, p.MsgID, p.By, p.N, p.NotFor...)
		return nil
	}()
	if err != nil {
		log.Printf("calls: keeping recording %s: %v", id, err)
		return
	}
	os.Remove(path)
}

// finishRecordings keeps what a previous run was recording when it stopped.
func (s *Server) finishRecordings(ctx context.Context) {
	pending, err := s.st.PendingRecordings(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("calls: unfinished recordings: %v", err)
		}
		return
	}
	for _, id := range pending {
		if s.recs.has(id) {
			continue
		}
		length, err := callrec.Recover(s.disk.RecordingPath(id))
		if err != nil && !errors.Is(err, callrec.ErrEmpty) && !errors.Is(err, os.ErrNotExist) {
			log.Printf("calls: recording %s: %v", id, err)
			continue
		}
		s.keepRecording(ctx, id, length)
	}
	files, _ := filepath.Glob(s.disk.RecordingPath("*"))
	for _, f := range files { // made just before a crash, never begun
		id := strings.TrimSuffix(filepath.Base(f), ".ogg")
		if !slices.Contains(pending, id) && !s.recs.has(id) {
			os.Remove(f)
		}
	}
}
