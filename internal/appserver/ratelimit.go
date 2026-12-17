package appserver

import (
	"context"
	"encoding/json"
)

// RateLimitWindow is one rolling quota window from account/rateLimits/read.
type RateLimitWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins *int64  `json:"windowDurationMins"`
	ResetsAt           *int64  `json:"resetsAt"`
}

// RateLimitCredits is the account credit balance metadata.
type RateLimitCredits struct {
	HasCredits bool            `json:"hasCredits"`
	Unlimited  bool            `json:"unlimited"`
	Balance    json.RawMessage `json:"balance"`
}

// RateLimit is one account rate-limit bucket.
type RateLimit struct {
	LimitID              string            `json:"limitId"`
	LimitName            *string           `json:"limitName"`
	Primary              *RateLimitWindow  `json:"primary"`
	Secondary            *RateLimitWindow  `json:"secondary"`
	Credits              *RateLimitCredits `json:"credits"`
	SpendControlReached  bool              `json:"spendControlReached"`
	PlanType             *string           `json:"planType"`
	RateLimitReachedType *string           `json:"rateLimitReachedType"`
}

// RateLimitsResult is the account/rateLimits/read response.
type RateLimitsResult struct {
	OrdinaryUsageAllowed  *bool                 `json:"ordinaryUsageAllowed"`
	RateLimits            *RateLimit            `json:"rateLimits"`
	RateLimitsByLimitID   map[string]RateLimit  `json:"rateLimitsByLimitId"`
	RateLimitResetCredits *RateLimitResetCredit `json:"rateLimitResetCredits"`
}

// RateLimitResetCredit lists reset credits available to the account.
type RateLimitResetCredit struct {
	AvailableCount int `json:"availableCount"`
}

// RateLimits asks the app-server for the signed-in account's rate limits.
func (c *Client) RateLimits(ctx context.Context) (*RateLimitsResult, error) {
	if err := c.ensure(ctx); err != nil {
		return nil, err
	}
	var out RateLimitsResult
	if err := c.call(ctx, "account/rateLimits/read", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
