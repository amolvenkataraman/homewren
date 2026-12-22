// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// BuiltinWorkerPID is the built-in worker's process id for net (tests).
func (s *Server) BuiltinWorkerPID(net string) int {
	if h := s.builtin.hosts[net]; h != nil {
		return h.Status().PID
	}
	return 0
}

// KickBuiltin asks the hosts to compare what runs with what should.
func (s *Server) KickBuiltin() { s.kickBuiltin() }

// BreakRecordings closes the files under the recordings in progress: every
// write fails from now on, as on a dying disk.
func (s *Server) BreakRecordings() {
	s.recs.mu.Lock()
	defer s.recs.mu.Unlock()
	for _, l := range s.recs.live {
		l.file.Close()
	}
}
