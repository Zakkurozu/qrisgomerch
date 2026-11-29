package gopay

import "context"

// SessionStore allows applications to persist credentials outside JSON files.
// Implementations must atomically reject stale versions. Applications sharing a
// refresh token across processes must also serialize access for the entire
// load/request/refresh operation, not only the final compare-and-swap.
type SessionStore interface {
	Load(context.Context) (Session, int64, error)
	CompareAndSwap(context.Context, int64, Session) (int64, error)
}

func OpenStoredClient(ctx context.Context, store SessionStore, options Options) (*Client, error) {
	if store == nil {
		return nil, fail(503, "session_store_required")
	}
	session, version, err := store.Load(ctx)
	if err != nil {
		return nil, err
	}
	if session.AccessToken == "" || session.RefreshToken == "" {
		return nil, fail(503, "session_incomplete_login_again")
	}
	c := NewClient(options)
	c.session, c.sessionVersion, c.store = session, version, store
	return c, nil
}
