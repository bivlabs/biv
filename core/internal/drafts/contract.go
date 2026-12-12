package drafts

import "context"

type Saver interface {
	Get(ctx context.Context, key Key) (Record, error)
	Put(ctx context.Context, change Change) (Receipt, error)
}
