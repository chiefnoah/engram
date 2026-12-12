package core

import (
	"context"

	"engram/internal/protocol"
)

// DateCheckMode selects whether AppendMemories enforces monotonic dates.
type DateCheckMode int

const (
	DateCheckNone DateCheckMode = iota + 1
	DateCheckMonotonic
)

// PutStatus reports the atomic tree summary write outcome.
type PutStatus int

const (
	PutSaved PutStatus = iota + 1
	PutAlreadySettled
	PutWrongOrder
)

// InitResult holds the namespace initialization result.
type InitResult struct {
	Created     bool
	MemoryCount int
	Config      Config
}

// ReadView provides consistent read-only access to one namespace inside a transaction.
type ReadView interface {
	Exists() bool
	Config() (Config, error)
	LogLen() (int, error)
	LogGet(id int) (protocol.Entry, error)
	LogSlice(lo, hi int) ([]protocol.Entry, error)
	LogScan(fn func(protocol.Entry) error) error
	TreeGet(blk Block) (string, bool, error)
	TreeCounts() (map[int]int, error)
}

// Store defines the persistence boundary implemented by the SQLite driver.
type Store interface {
	InitNamespace(ctx context.Context, ns string) (InitResult, error)
	ReadTx(ctx context.Context, ns string, fn func(ReadView) error) error
	AppendMemories(ctx context.Context, ns string, items []protocol.ImportItem, mode DateCheckMode) (baseID int, total int, err error)
	PutSummary(ctx context.Context, ns string, blk Block, summary string) (PutStatus, error)
	DropSummaries(ctx context.Context, ns string, blk Block) ([]Block, error)
	UpdateConfig(ctx context.Context, ns string, updates map[string]*int) (Config, error)
}
