package app

import (
	"sync"

	"github.com/ZahakJ/concord/internal/calllog"
)

// The local call log (internal/calllog): call mechanics only, sanitized at
// its boundary, bounded, owner-only, on by default and switchable in
// Settings. It is how a call that would not connect is understood afterwards
// from this device alone.

var callLogs sync.Map // data dir -> *calllog.Log: one per directory, shared by every Service on it

// calls is this service's call log.
func (s *Service) calls() *calllog.Log {
	if s == nil || s.dataDir == "" {
		return nil
	}
	if l, ok := callLogs.Load(s.dataDir); ok {
		return l.(*calllog.Log)
	}
	l, _ := callLogs.LoadOrStore(s.dataDir, calllog.Open(s.dataDir, !LoadNetConfig(s.dataDir).CallLogOff))
	return l.(*calllog.Log)
}

// LogCall records one call event from the page or the core. What the log
// does not know it drops (calllog.Sanitize).
func (s *Service) LogCall(kind string, fields map[string]any) { s.calls().Record(kind, fields) }

// CallLogOn reports whether the log records.
func (s *Service) CallLogOn() bool { return s.calls().On() }

// SetCallLog turns the log on or off for the running session; SaveCallLog
// keeps the choice.
func (s *Service) SetCallLog(on bool) { s.calls().SetOn(on) }

// ClearCallLog deletes what the log holds.
func (s *Service) ClearCallLog() error { return s.calls().Clear() }
