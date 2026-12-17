// Package quota reads account-level quota / subscription usage for agent
// backends authenticated without a metered API key (ChatGPT sign-in, Kiro
// AWS login, Kimi Code managed account). API-key-only providers have no
// quota endpoint and are simply absent from the snapshot map.
package quota

import (
	"context"
	"time"
)

// Window is one usage meter / quota window for an account.
type Window struct {
	ID          string   `json:"id,omitempty"`
	Label       string   `json:"label"`
	UsedPercent float64  `json:"used_percent"`
	Used        *float64 `json:"used,omitempty"`
	Limit       *float64 `json:"limit,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	ResetsAt    string   `json:"resets_at,omitempty"` // RFC3339
}

// Extra describes a non-window balance such as pay-as-you-go credits.
type Extra struct {
	Label     string   `json:"label,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Remaining *float64 `json:"remaining,omitempty"`
	Currency  string   `json:"currency,omitempty"`
}

// Snapshot is the normalized quota view for one provider account.
type Snapshot struct {
	Title     string    `json:"title,omitempty"`
	Plan      string    `json:"plan,omitempty"`
	Windows   []Window  `json:"windows,omitempty"`
	Extra     *Extra    `json:"extra,omitempty"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Provider fetches a provider's current quota snapshot. Implementations are
// expected to cache short-lived results because upstream endpoints can be
// aggressively rate limited.
type Provider interface {
	Quota(context.Context) (Snapshot, error)
}

func floatPtr(v float64) *float64 { return &v }

func cloneSnapshot(s Snapshot) Snapshot {
	if len(s.Windows) > 0 {
		s.Windows = append([]Window(nil), s.Windows...)
		for i := range s.Windows {
			if s.Windows[i].Used != nil {
				s.Windows[i].Used = floatPtr(*s.Windows[i].Used)
			}
			if s.Windows[i].Limit != nil {
				s.Windows[i].Limit = floatPtr(*s.Windows[i].Limit)
			}
			if s.Windows[i].Remaining != nil {
				s.Windows[i].Remaining = floatPtr(*s.Windows[i].Remaining)
			}
		}
	}
	if s.Extra != nil {
		e := *s.Extra
		s.Extra = &e
	}
	return s
}
