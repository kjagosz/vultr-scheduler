package notify

import (
	"fmt"
	"net/http"
	"strings"
)

// Notifier is implemented to satisfy domain.Notifier via simple wrapper types.
// We keep it internal to avoid adding dependencies to domain.

type Notifier interface{
	Notify(level, msg string)
}

type Noop struct{}

func (Noop) Notify(level, msg string) { /* no-op */ }

type Ntfy struct{ URL string }

func (n Ntfy) Notify(level, msg string) {
	if strings.TrimSpace(n.URL) == "" {
		return
	}
	go func(){
		req, _ := http.NewRequest(http.MethodPost, n.URL, strings.NewReader(msg))
		req.Header.Set("Title", fmt.Sprintf("Vultr Scheduler: %s", strings.Title(level)))
		switch strings.ToLower(level) {
		case "error":
			req.Header.Set("Priority", "5")
		case "warn":
			req.Header.Set("Priority", "4")
		default:
			req.Header.Set("Priority", "3")
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()
}
