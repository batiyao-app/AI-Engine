package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// gpuLease takes a turn on the card from WIS before work that runs outside
// it (speech, music, voices), exactly as Story Studio's gpuqueue does: WIS
// finishes or stands down what it is doing and unloads its models, the
// caller does its work, then hands the lease back. Without it a job beside
// a WIS picture runs out of memory.
type gpuLease struct {
	url, key string
	client   *http.Client
}

func newGPULease(url, keyEnv string) *gpuLease {
	if url == "" {
		return nil
	}
	return &gpuLease{url: strings.TrimSuffix(url, "/"), key: os.Getenv(keyEnv), client: &http.Client{Timeout: 17 * time.Minute}}
}

func (l *gpuLease) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, l.url+path, r)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+l.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, nil
}

// take waits for a turn (WIS answers when the card is free, or 503 to ask
// again) and confirms it at once, as an unconfirmed lease lapses. It
// returns a release function.
func (l *gpuLease) take(ctx context.Context, label string, hold time.Duration) (func(), error) {
	if l == nil {
		return func() {}, nil
	}
	secs := int(hold.Seconds())
	for {
		code, data, err := l.do(ctx, http.MethodPost, "/v1/gpu/lease", map[string]any{"label": label, "hold_seconds": secs})
		if err != nil {
			return nil, fmt.Errorf("gpu lease: %w", err)
		}
		if code == http.StatusServiceUnavailable {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
			}
			continue
		}
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		if code >= 300 || json.Unmarshal(data, &out) != nil || out.LeaseID == "" {
			return nil, fmt.Errorf("gpu lease answered %d: %s", code, tail(data))
		}
		if code, _, err := l.do(ctx, http.MethodPost, "/v1/gpu/lease/"+out.LeaseID+"/renew", map[string]any{"hold_seconds": secs}); err != nil || code != 200 {
			l.release(out.LeaseID)
			return nil, fmt.Errorf("gpu lease %s could not be confirmed (%d, %v)", out.LeaseID, code, err)
		}
		id := out.LeaseID
		return func() { l.release(id) }, nil
	}
}

func (l *gpuLease) release(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, _ = l.do(ctx, http.MethodDelete, "/v1/gpu/lease/"+id, nil)
}
