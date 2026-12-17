package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	sliderWidth    = 320
	sliderHeight   = 160
	sliderSize     = 48
	challengeTTL   = 120 * time.Second
	sliderTokenTTL = 180 * time.Second
	sliderPrefix   = "captcha:slider:"
)

var (
	errSliderFailed   = infraerrors.BadRequest("CAPTCHA_SLIDER_FAILED", "Puzzle verification failed or expired. Please retry.")
	errSliderRequired = infraerrors.BadRequest("CAPTCHA_REQUIRED", "Please complete slider verification and retry.")
)

type SliderChallenge struct {
	ID         string `json:"challenge_id"`
	Background string `json:"bg_image"`
	Piece      string `json:"piece_image"`
	Y          int    `json:"piece_y"`
	Width      int    `json:"bg_width"`
	Height     int    `json:"bg_height"`
	Size       int    `json:"piece_size"`
	Expires    int    `json:"expires_in"`
}

type sliderAnswer struct {
	Target  int    `json:"target_x"`
	IP      string `json:"client_ip"`
	Created int64  `json:"created_at_ms"`
}

type SliderAttempt struct {
	ID       string `json:"challenge_id"`
	X        int    `json:"x"`
	Duration int    `json:"duration_ms"`
	// Horizontal positions in original image pixels, in pointer event order.
	Track []int `json:"track"`
}

type SliderTicket struct {
	Verified bool   `json:"verified"`
	Token    string `json:"token"`
	Expires  int    `json:"expires_in"`
}

func sliderID() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func sliderRandom(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	} // crypto/rand.Reader aborts on entropy failure.
	return int(v.Int64())
}

func (s *AuthService) sliderAllowed(ctx context.Context, ip, action string) error {
	if s.sliderCache == nil || s.settingService == nil || ip == "" {
		return ErrServiceUnavailable
	}
	n, err := s.sliderCache.CountRequest(ctx, sliderPrefix+action+":limit:"+ip)
	if err != nil {
		return ErrServiceUnavailable
	}
	if n > 20 {
		return infraerrors.TooManyRequests("CAPTCHA_RATE_LIMIT", "Please retry in a minute.")
	}
	cfg, err := s.settingService.GetCaptchaProviderConfig(ctx)
	if err != nil {
		return ErrServiceUnavailable
	}
	if !cfg.LocalSliderEnabled {
		return infraerrors.Forbidden("CAPTCHA_DISABLED", "Slider verification is disabled.")
	}
	if cfg.TurnstileEnabled || cfg.Tencent.Enabled || cfg.Aliyun.Enabled {
		return ErrCaptchaProviderConflict
	}
	return nil
}

func (s *AuthService) NewSliderChallenge(ctx context.Context, ip string) (*SliderChallenge, error) {
	if err := s.sliderAllowed(ctx, ip, "challenge"); err != nil {
		return nil, err
	}
	x, y := 76+sliderRandom(sliderWidth-sliderSize-84), 8+sliderRandom(sliderHeight-sliderSize-16)
	bg, piece, err := sliderImages(x, y)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	id := sliderID()
	value, err := json.Marshal(sliderAnswer{x, ip, time.Now().UnixMilli()})
	if err != nil || s.sliderCache.Put(ctx, sliderPrefix+"challenge:"+id, string(value), challengeTTL) != nil {
		return nil, ErrServiceUnavailable
	}
	return &SliderChallenge{id, bg, piece, y, sliderWidth, sliderHeight, sliderSize, int(challengeTTL.Seconds())}, nil
}

func (a SliderAttempt) plausible(target int) bool {
	if a.X < target-6 || a.X > target+6 || a.Duration < 180 || a.Duration > 30000 || len(a.Track) < 4 || len(a.Track) > 300 {
		return false
	}
	if a.Track[0] > 6 || a.Track[len(a.Track)-1] != a.X {
		return false
	}
	intermediate := false
	for _, x := range a.Track {
		if x < 0 || x > sliderWidth-sliderSize {
			return false
		}
		if x > a.X/8 && x < a.X*7/8 {
			intermediate = true
		}
	}
	return intermediate
}

func (s *AuthService) VerifySlider(ctx context.Context, ip string, a SliderAttempt) (*SliderTicket, error) {
	if err := s.sliderAllowed(ctx, ip, "verify"); err != nil {
		return nil, err
	}
	if len(a.ID) != 64 {
		return nil, errSliderFailed
	}
	raw, err := s.sliderCache.Take(ctx, sliderPrefix+"challenge:"+a.ID)

	if err != nil {
		return nil, ErrServiceUnavailable
	}
	var answer sliderAnswer
	if json.Unmarshal([]byte(raw), &answer) != nil || answer.IP != ip || time.Now().UnixMilli()-answer.Created < 150 || !a.plausible(answer.Target) {
		return nil, errSliderFailed
	}
	token := sliderID()
	if s.sliderCache.Put(ctx, sliderPrefix+"token:"+token, ip, sliderTokenTTL) != nil {
		return nil, ErrServiceUnavailable
	}
	return &SliderTicket{true, token, int(sliderTokenTTL.Seconds())}, nil
}

func (s *AuthService) consumeSliderToken(ctx context.Context, p CaptchaProof) error {
	if s.sliderCache == nil || p.SecurityIP == "" {
		return ErrServiceUnavailable
	}
	if len(p.LocalSliderToken) != 64 {
		return errSliderRequired
	}
	ip, err := s.sliderCache.Take(ctx, sliderPrefix+"token:"+p.LocalSliderToken)
	if err != nil {
		return ErrServiceUnavailable
	}
	if ip != p.SecurityIP {
		return errSliderRequired
	}
	return nil
}

type sliderLogin struct {
	email string
	keys  []string
}

func (s *AuthService) checkSliderLogin(ctx context.Context, l *sliderLogin, p CaptchaProof) error {
	if s.sliderCache == nil || p.SecurityIP == "" {
		return ErrServiceUnavailable
	}
	normalized := strings.ToLower(strings.TrimSpace(l.email))
	l.keys = []string{fmt.Sprintf("%semail:%x", sliderPrefix, sha256.Sum256([]byte(normalized))), sliderPrefix + "ip:" + p.SecurityIP}
	required, err := s.sliderCache.LoginRequiresCaptcha(ctx, l.keys, "")
	if err != nil {
		return ErrServiceUnavailable
	}
	if required || p.LocalSliderToken != "" {
		return s.consumeSliderToken(ctx, p)
	}
	return nil
}

func (s *AuthService) LoginWithCaptcha(ctx context.Context, email, password string, p CaptchaProof, remoteIP string) (string, *User, error) {
	login := sliderLogin{email: email}
	if err := s.verifyCaptcha(ctx, p, remoteIP, &login, false); err != nil {
		return "", nil, err
	}
	token, user, err := s.Login(ctx, email, password)
	if login.keys != nil {
		// A disconnected client must not be able to suppress a failed attempt.
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		var cacheErr error
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			var required bool
			required, cacheErr = s.sliderCache.LoginRequiresCaptcha(save, login.keys, sliderID())
			if required && p.LocalSliderToken == "" {
				err = errSliderRequired
			}
		case err == nil:
			cacheErr = s.sliderCache.ClearEmail(save, login.keys[0])
		}
		if cacheErr != nil {
			return "", nil, ErrServiceUnavailable
		}
	}
	return token, user, err
}
