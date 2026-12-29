package telegram

import (
	"cmp"
	"context"
	"slices"
	"sync"

	app "github.com/univers42/jobRadar42/internal/application"
)

const inboxCapacity = 200

type Inbox struct {
	mu      sync.Mutex
	updates []app.Update
}

func (b *Inbox) search(id int64) (int, bool) {
	return slices.BinarySearchFunc(b.updates, id, func(u app.Update, id int64) int { return cmp.Compare(u.ID, id) })
}

func (b *Inbox) Add(u app.Update) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	i, found := b.search(u.ID)
	if found {
		return true
	}
	if len(b.updates) >= inboxCapacity {
		return false
	}
	b.updates = slices.Insert(b.updates, i, u)
	return true
}

func (b *Inbox) Poll(ctx context.Context, offset int64, limit int) ([]app.Update, error) {
	if limit < 1 || limit > maxUpdateLimit {
		return nil, invalid("webhook inbox", "limit must be between 1 and 100")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	i, _ := b.search(offset)
	b.updates = slices.Delete(b.updates, 0, i)
	return slices.Clone(b.updates[:min(limit, len(b.updates))]), nil
}

func (b *Inbox) Messenger(client app.Messenger) app.Messenger {
	return inboxMessenger{Messenger: client, inbox: b}
}

type inboxMessenger struct {
	app.Messenger
	inbox *Inbox
}

func (m inboxMessenger) Poll(ctx context.Context, offset int64, limit int) ([]app.Update, error) {
	return m.inbox.Poll(ctx, offset, limit)
}
