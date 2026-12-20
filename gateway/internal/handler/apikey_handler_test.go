package handler

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/akz4ol/gatewayops/gateway/internal/domain"
	"github.com/rs/zerolog"
)

func TestCreateKeyRPM(t *testing.T) {
	h := NewAPIKeyHandler(zerolog.Nop(), nil, 17)
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"name":"default"}`, 17},
		{`{"name":"custom","rate_limit":3}`, 3},
	} {
		w := httptest.NewRecorder()
		h.Create(w, httptest.NewRequest("POST", "/v1/api-keys", strings.NewReader(tc.body)))
		var created domain.APIKeyCreated
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != 201 || created.RateLimit != tc.want {
			t.Errorf("status %d RPM %d, want 201 RPM %d: %v", w.Code, created.RateLimit, tc.want, err)
		}
	}
}
