package runtime

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/AlexanderTar/swarmrun/internal/items"
)

// itemlessKinds are the request kinds that belong to no item. Their decisions go to the handler
// registered for the kind, whether they come from the board, the CLI, the menu bar, an
// assistant or a native answer: every one of those ends in resolve.
var itemlessKinds = map[RequestKind]bool{KindSwarmUpdate: true, KindMCPShare: true}

// RequestDecision is what the user decided on an item-less request.
type RequestDecision struct {
	State   RequestState // "approved" or "changes_requested"
	Comment string
	Via     string
}

// RequestHandler carries out a decision on an item-less request. It runs inside the
// transaction that records the decision, so an error leaves the request open to decide again;
// start long work in the background and return.
type RequestHandler func(ctx context.Context, tx *sql.Tx, req Request, d RequestDecision) error

type reqHandlers struct {
	mu sync.RWMutex
	m  map[RequestKind]RequestHandler
}

// RegisterRequestHandler sets the handler for an item-less request kind.
func (s *Store) RegisterRequestHandler(kind RequestKind, h RequestHandler) {
	s.reqHandlers.mu.Lock()
	defer s.reqHandlers.mu.Unlock()
	if s.reqHandlers.m == nil {
		s.reqHandlers.m = map[RequestKind]RequestHandler{}
	}
	s.reqHandlers.m[kind] = h
}

// dispatchRequestHandler runs inside resolve's transaction for an item-less request. A kind with
// no registered handler is refused, so a decision is never recorded that nothing will act on.
func (s *Store) dispatchRequestHandler(ctx context.Context, tx *sql.Tx, req Request, d RequestDecision) error {
	if !itemlessKinds[req.Kind] {
		return nil
	}
	s.reqHandlers.mu.RLock()
	h := s.reqHandlers.m[req.Kind]
	s.reqHandlers.mu.RUnlock()
	if h == nil {
		return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("Nothing handles %s requests.", req.Kind)}
	}
	if d.State != "approved" && d.State != "changes_requested" {
		return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("A %s request is approved or sent back for changes, not %s.", req.Kind, d.State)}
	}
	return h(ctx, tx, req, d)
}
