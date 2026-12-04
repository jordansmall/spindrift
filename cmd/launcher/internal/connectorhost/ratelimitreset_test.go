package connectorhost

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestRateLimit(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	date := now.Add(90 * time.Second)
	ceiling := now.Add(maxRateLimitWait)
	cases := map[string]struct {
		status    int
		headers   map[string]string
		body      string
		wantKind  string
		wantReset time.Time
	}{
		"retry-after seconds":                 {429, map[string]string{"Retry-After": "30"}, "", RateLimitSecondary, now.Add(30 * time.Second)},
		"retry-after date":                    {403, map[string]string{"Retry-After": date.Format(http.TimeFormat)}, "", RateLimitSecondary, date},
		"retry-after wins":                    {403, map[string]string{"Retry-After": "5", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1700000100"}, "", RateLimitPrimary, now.Add(5 * time.Second)},
		"primary reset":                       {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1700000100"}, "", RateLimitPrimary, time.Unix(1_700_000_100, 0)},
		"primary without reset":               {403, map[string]string{"X-RateLimit-Remaining": "0"}, "", RateLimitPrimary, time.Time{}},
		"reset needs empty":                   {403, map[string]string{"X-RateLimit-Remaining": "4", "X-RateLimit-Reset": "1700000100"}, "", "", time.Time{}},
		"secondary body":                      {403, nil, "You have exceeded a Secondary Rate Limit", RateLimitSecondary, time.Time{}},
		"plain 403":                           {403, nil, "forbidden", "", time.Time{}},
		"unparseable":                         {429, map[string]string{"Retry-After": "soon"}, "", RateLimitSecondary, time.Time{}},
		"negative":                            {429, map[string]string{"Retry-After": "-3"}, "", RateLimitSecondary, time.Time{}},
		"none reported":                       {429, nil, "", RateLimitSecondary, time.Time{}},
		"not a limit status":                  {200, map[string]string{"Retry-After": "30"}, "", "", time.Time{}},
		"huge retry-after":                    {429, map[string]string{"Retry-After": "99999999999999"}, "", RateLimitSecondary, ceiling},
		"retry-after past int64":              {429, map[string]string{"Retry-After": "99999999999999999999"}, "", RateLimitSecondary, time.Time{}},
		"far retry-after date":                {429, map[string]string{"Retry-After": now.Add(48 * time.Hour).Format(http.TimeFormat)}, "", RateLimitSecondary, ceiling},
		"far primary reset":                   {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "9999999999999"}, "", RateLimitPrimary, ceiling},
		"unusable retry-after falls to reset": {403, map[string]string{"Retry-After": "soon", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1700000100"}, "", RateLimitPrimary, time.Unix(1_700_000_100, 0)},
		"primary reset already past":          {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1699999000"}, "", RateLimitPrimary, time.Unix(1_699_999_000, 0)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range c.headers {
				h.Set(k, v)
			}
			got := rateLimit(c.status, h, []byte(c.body), now)
			if got.kind != c.wantKind || !got.reset.Equal(c.wantReset) {
				t.Errorf("rateLimit = {%q, %v}, want {%q, %v}", got.kind, got.reset, c.wantKind, c.wantReset)
			}
			if got.kind == "" && (got.retryAfter != "" || !got.reset.IsZero()) {
				t.Errorf("a non-limit carries %+v", got)
			}
		})
	}
}

// requestingEngine sets host.limit as an http_request would, then gives
// scriptedEngine's scripted answer.
type requestingEngine struct {
	scriptedEngine
	host  *networkCalls
	limit rateLimitSignal
}

func (e requestingEngine) call(ctx context.Context, req []byte) ([]byte, error) {
	e.host.limit = e.limit
	return e.scriptedEngine.call(ctx, req)
}

// A guest error after a request the host saw rate limited is RateLimited with
// that reset, whatever class the guest named; after any other request it keeps
// the guest's class and has no reset.
func TestExchangeReclassifiesAHostSeenRateLimit(t *testing.T) {
	reset := time.Unix(1_700_000_100, 0)
	limited := rateLimitSignal{kind: RateLimitPrimary, reset: reset}
	cases := map[string]struct {
		class     string
		limit     rateLimitSignal
		wantClass Class
		wantReset time.Time
	}{
		"guest rate-limited":       {"rate-limited", limited, RateLimited, reset},
		"guest auth on a 403":      {"auth", limited, RateLimited, reset},
		"limit without a reset":    {"auth", rateLimitSignal{kind: RateLimitSecondary}, RateLimited, time.Time{}},
		"auth after no limit":      {"auth", rateLimitSignal{}, Auth, time.Time{}},
		"transient after no limit": {"transient", rateLimitSignal{}, Transient, time.Time{}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resp := []byte(`{"error":"slow down","class":"` + c.class + `"}`)
			host := &networkCalls{}
			conn := &Connector{engine: requestingEngine{scriptedEngine{resp}, host, c.limit}, now: time.Now, host: host}
			err := conn.Call(context.Background(), "issue.get", struct{}{}, nil)
			var ce *CallError
			if !errors.As(err, &ce) || ce.Class != c.wantClass || !ce.Reset.Equal(c.wantReset) {
				t.Errorf("err = %v (%+v), want class %q Reset %v", err, ce, c.wantClass, c.wantReset)
			}
		})
	}
}
