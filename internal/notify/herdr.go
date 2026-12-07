package notify

import (
	"context"
	"errors"
)

func init() {
	Register("herdr", func(d Deps) (Notifier, error) {
		if d.Herdr == nil {
			return nil, errors.New("needs a herdr client")
		}
		return herdrNotifier{d}, nil
	})
}

// herdrNotifier shows the notification inside herdr (`herdr notification show`).
// Lost when no client is attached to herdr (it answers no_foreground_client).
type herdrNotifier struct{ d Deps }

func (herdrNotifier) Name() string { return "herdr" }

func (h herdrNotifier) Notify(ctx context.Context, n Notification) error {
	return h.d.Herdr.Notify(ctx, n.Title, n.Body)
}
