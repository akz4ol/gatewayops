// Package auth provides API key authentication.
package auth

import (
	"context"
	cryptoRand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/akz4ol/gatewayops/gateway/internal/domain"
	"github.com/akz4ol/gatewayops/gateway/internal/middleware"
	"github.com/google/uuid"
)

var (
	ErrInvalidKey = errors.New("invalid API key")
	ErrExpiredKey = errors.New("API key has expired")
	ErrRevokedKey = errors.New("API key has been revoked")
)

// KeyLookup supplies the identity and quota persisted at key creation.
type KeyLookup interface {
	GetByHash(context.Context, string) (*domain.APIKey, error)
}

type Store struct {
	keys     KeyLookup
	demoMode bool
}

func NewStore(keys KeyLookup, demoMode bool) *Store {
	return &Store{keys: keys, demoMode: demoMode}
}

// ValidateAPIKey resolves the quota on every request so edits apply immediately.
func (s *Store) ValidateAPIKey(ctx context.Context, apiKey string) (*middleware.AuthInfo, error) {
	key, err := s.keys.GetByHash(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	if key == nil {
		if !s.demoMode || !strings.HasPrefix(apiKey, "gwo_") {
			return nil, ErrInvalidKey
		}
		// Synthetic demo keys have no database ID. Never use the raw secret as a bucket name.
		return &middleware.AuthInfo{
			KeyID: "demo-" + hashKey(apiKey), APIKeyID: uuid.New(),
			OrgID:       uuid.MustParse("00000000-0000-0000-0000-000000000001"),
			UserID:      uuid.MustParse("00000000-0000-0000-0000-000000000002"),
			Environment: "demo", Permissions: []string{"*"},
		}, nil
	}
	if key.Revoked {
		return nil, ErrRevokedKey
	}
	if key.ExpiresAt != nil && !time.Now().Before(*key.ExpiresAt) {
		return nil, ErrExpiredKey
	}
	info := &middleware.AuthInfo{
		KeyID: key.ID.String(), APIKeyID: key.ID, OrgID: key.OrgID, UserID: key.CreatedBy,
		Environment: key.Environment, Permissions: key.Permissions, RateLimit: key.RateLimit,
	}
	if key.TeamID != nil {
		info.TeamID = *key.TeamID
	}
	return info, nil
}

// hashKey creates a SHA-256 hash of the API key for stable key identification.
func hashKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// GenerateAPIKey generates a new API key.
// Format: gwo_{env}_{32_random_chars}
func GenerateAPIKey(env string) (string, error) {
	randomBytes := make([]byte, 16)
	if _, err := cryptoRand.Read(randomBytes); err != nil {
		return "", err
	}

	randomStr := hex.EncodeToString(randomBytes)
	return "gwo_" + env + "_" + randomStr, nil
}

// HashAPIKey creates a simple hash of an API key for storage (demo mode).
func HashAPIKey(apiKey string, cost int) (string, error) {
	return hashKey(apiKey), nil
}
