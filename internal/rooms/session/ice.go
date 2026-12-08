package session

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/rooms/origin"
	"otto/internal/secrets"
	"otto/internal/settings"
	"strings"
	"time"
	"unicode"
)

const turnSecretKey = "otto:rooms:turn-shared-secret"

type ICEOptions struct {
	Settings *settings.SettingsRepo
	Secrets  secrets.SecretStore
	BaseURL  string
	Now      func() time.Time
}
type ICE struct {
	settings *settings.SettingsRepo
	secrets  secrets.SecretStore
	baseURL  string
	now      func() time.Time
}
type RoomSettings struct {
	PublicOrigin         string   `json:"public_origin"`
	STUNURLs             []string `json:"stun_urls"`
	TURNURLs             []string `json:"turn_urls"`
	RelayOnly            bool     `json:"relay_only"`
	TURNSecretConfigured bool     `json:"turn_secret_configured"`
}
type RoomSettingsRequest struct {
	PublicOrigin string   `json:"public_origin"`
	STUNURLs     []string `json:"stun_urls"`
	TURNURLs     []string `json:"turn_urls"`
	RelayOnly    bool     `json:"relay_only"`
	TURNSecret   *string  `json:"turn_secret"`
}

func NewICE(o ICEOptions) (*ICE, error) {
	if o.Settings == nil || o.Secrets == nil {
		return nil, errors.New("room ICE requires actual settings and secret stores")
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	return &ICE{settings: o.Settings, secrets: o.Secrets, baseURL: o.BaseURL, now: now}, nil
}
func ValidOrigin(value string) (string, error) { return origin.Valid(value) }
func validICEURLs(items []string, turn bool) error {
	if len(items) > 8 {
		return invalid("At most eight ICE URLs are supported")
	}
	prefix, secure := "stun:", "stuns:"
	if turn {
		prefix, secure = "turn:", "turns:"
	}
	for _, item := range items {
		_, host, colon := strings.Cut(item, ":")
		if len(item) > 512 || !(strings.HasPrefix(item, prefix) || strings.HasPrefix(item, secure)) || strings.Contains(item, "@") || strings.IndexFunc(item, unicode.IsSpace) >= 0 || !colon || host == "" {
			return invalid("Enter STUN/TURN URLs without embedded credentials")
		}
	}
	return nil
}
func (s *ICE) value(ctx context.Context, key string) (any, error) {
	raw, err := s.settings.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	return orderedjson.Decode(raw)
}
func property(value any, key string) any {
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return nil
	}
	v, _ := object.Get(key)
	return v
}
func urls(value any) []string {
	result := []string{}
	array, ok := value.([]any)
	if !ok {
		return result
	}
	for _, v := range array {
		if text, ok := v.(string); ok {
			result = append(result, text)
		}
	}
	return result
}
func boolValue(value any) bool { b, _ := value.(bool); return b }
func (s *ICE) PublicOrigin(ctx context.Context) (string, error) {
	value, err := s.value(ctx, "room_public_origin")
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		text = s.baseURL
	}
	return ValidOrigin(text)
}
func (s *ICE) Settings(ctx context.Context) (RoomSettings, error) {
	value, err := s.value(ctx, "room_ice")
	if err != nil {
		return RoomSettings{}, err
	}
	storedOrigin, err := s.value(ctx, "room_public_origin")
	if err != nil {
		return RoomSettings{}, err
	}
	public, ok := storedOrigin.(string)
	if !ok {
		public = s.baseURL
	}
	secret, present, err := s.secrets.Get(turnSecretKey)
	if err != nil {
		return RoomSettings{}, err
	}
	return RoomSettings{PublicOrigin: public, STUNURLs: urls(property(value, "stun_urls")), TURNURLs: urls(property(value, "turn_urls")), RelayOnly: boolValue(property(value, "relay_only")), TURNSecretConfigured: present && secret != ""}, nil
}
func (s *ICE) PutSettings(ctx context.Context, req RoomSettingsRequest) (RoomSettings, error) {
	public, err := ValidOrigin(req.PublicOrigin)
	if err != nil {
		return RoomSettings{}, err
	}
	if err := validICEURLs(req.STUNURLs, false); err != nil {
		return RoomSettings{}, err
	}
	if err := validICEURLs(req.TURNURLs, true); err != nil {
		return RoomSettings{}, err
	}
	if req.TURNSecret != nil {
		secret := *req.TURNSecret
		if len(secret) > 4096 {
			return RoomSettings{}, invalid("TURN secret is too long")
		}
		if secret == "" {
			if err := s.secrets.Delete(turnSecretKey); err != nil {
				return RoomSettings{}, err
			}
		} else if err := s.secrets.Put(turnSecretKey, secret); err != nil {
			return RoomSettings{}, err
		}
	}
	raw, err := orderedjson.Marshal(public)
	if err != nil {
		return RoomSettings{}, err
	}
	if err := s.settings.Put(ctx, "room_public_origin", json.RawMessage(raw)); err != nil {
		return RoomSettings{}, err
	}
	stun, turn := req.STUNURLs, req.TURNURLs
	if stun == nil {
		stun = []string{}
	}
	if turn == nil {
		turn = []string{}
	}
	value := orderedjson.New()
	value.Set("stun_urls", stun)
	value.Set("turn_urls", turn)
	value.Set("relay_only", req.RelayOnly)
	value.Set("turn_secret_key", turnSecretKey)
	raw, err = orderedjson.Marshal(value)
	if err != nil {
		return RoomSettings{}, err
	}
	if err := s.settings.Put(ctx, "room_ice", json.RawMessage(raw)); err != nil {
		return RoomSettings{}, err
	}
	return s.Settings(ctx)
}
func (s *ICE) Configuration(ctx context.Context, member string) (Event, error) {
	value, err := s.value(ctx, "room_ice")
	if err != nil {
		return Event{}, err
	}
	stun, turn := urls(property(value, "stun_urls")), urls(property(value, "turn_urls"))
	if err := validICEURLs(stun, false); err != nil {
		return Event{}, err
	}
	if err := validICEURLs(turn, true); err != nil {
		return Event{}, err
	}
	expires := s.now().UTC().Add(10 * time.Minute)
	stamp, _ := chronotime.FromTime(expires)
	servers := []IceServer{}
	if len(stun) > 0 {
		servers = append(servers, IceServer{URLs: stun})
	}
	secret := ""
	if len(turn) > 0 {
		v, present, err := s.secrets.Get(turnSecretKey)
		if err != nil {
			return Event{}, err
		}
		if present {
			secret = v
		}
	}
	configured := secret != ""
	if configured {
		username := fmt.Sprintf("%d:%s", expires.Unix(), member)
		mac := hmac.New(sha1.New, []byte(secret))
		_, _ = mac.Write([]byte(username))
		credential := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		servers = append(servers, IceServer{URLs: turn, Username: &username, Credential: &credential})
	}
	return Event{Type: "ice", IceServers: servers, RelayConfigured: configured, RelayOnly: boolValue(property(value, "relay_only")), ExpiresAt: stamp.RFC3339()}, nil
}
