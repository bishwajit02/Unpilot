package session

import (
	"github.com/unpilot/unpilot/packages/protocol/go"
)

func (s *Session) handleFS(f protocol.Frame) {
	var req protocol.FSRequest
	if err := f.Decode(&req); err != nil {
		s.sendError(protocol.ChannelFS, "bad_request", err.Error(), 0)
		return
	}
	respond := func(data any, err error) {
		r := protocol.Result{ID: req.ID, OK: err == nil, Data: data}
		if err != nil {
			r.Error = err.Error()
			r.Data = nil
		}
		s.reply(protocol.ChannelFS, protocol.MsgFsResult, r)
	}
	// Requests are handled in order (a write followed by a read must see the
	// write), except search, which can be slow.
	switch f.Type {
	case protocol.MsgFsList:
		respond(s.a.FS.List(req.Path, req.Recursive))
	case protocol.MsgFsRead:
		b, err := s.a.FS.Read(req.Path)
		respond(b, err)
	case protocol.MsgFsWrite:
		respond(nil, s.a.FS.Write(req.Path, req.Content))
	case protocol.MsgFsMkdir:
		respond(nil, s.a.FS.Mkdir(req.Path))
	case protocol.MsgFsRename:
		respond(nil, s.a.FS.Rename(req.From, req.To))
	case protocol.MsgFsDelete:
		respond(nil, s.a.FS.Delete(req.Path))
	case protocol.MsgFsSearch:
		go func() { respond(s.a.FS.Search(s.ctx, req.Query, req.Regex, req.Glob)) }()
	default:
		s.sendError(protocol.ChannelFS, "unknown_type", "unexpected "+f.Name()+" on fs channel", req.ID)
	}
}
