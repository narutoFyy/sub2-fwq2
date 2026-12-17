//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/slidercache"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func testSlider(t *testing.T) (*AuthService, *miniredis.Miniredis) {
	r := miniredis.RunT(t)
	s := newAuthServiceForCaptchaTest(map[string]string{SettingKeyLocalSliderCaptchaEnabled: "true"}, true, nil, nil)
	client := redis.NewClient(&redis.Options{Addr: r.Addr(), MaxRetries: -1})
	s.sliderCache = slidercache.New(client)
	t.Cleanup(func() { _ = client.Close() })
	return s, r
}

func TestSliderSingleUse(t *testing.T) {
	s, r := testSlider(t)
	ctx := context.Background()
	issue := func() SliderAttempt {
		c, err := s.NewSliderChallenge(ctx, "ip")
		require.NoError(t, err)
		b, err := json.Marshal(c)
		require.NoError(t, err)
		require.NotContains(t, string(b), "target_x")
		require.Contains(t, c.Piece, "data:image/png;base64,")
		key := sliderPrefix + "challenge:" + c.ID
		require.Equal(t, challengeTTL, r.TTL(key))
		raw, err := r.Get(key)
		require.NoError(t, err)
		var a sliderAnswer
		require.NoError(t, json.Unmarshal([]byte(raw), &a))
		a.Created -= 500
		rawBytes, err := json.Marshal(a)
		require.NoError(t, err)
		require.NoError(t, r.Set(key, string(rawBytes)))
		r.SetTTL(key, challengeTTL)
		return SliderAttempt{c.ID, a.Target + 6, 450, []int{0, 33, 70, a.Target + 6}}
	}
	a := issue()
	results := make(chan *SliderTicket, 2)
	for range 2 {
		go func() { v, _ := s.VerifySlider(ctx, "ip", a); results <- v }()
	}
	one, two := <-results, <-results
	require.NotEqual(t, one == nil, two == nil)
	if one == nil {
		one = two
	}
	require.Len(t, one.Token, 64)
	require.Equal(t, sliderTokenTTL, r.TTL(sliderPrefix+"token:"+one.Token))
	p := CaptchaProof{SecurityIP: "ip", LocalSliderToken: one.Token}
	require.NoError(t, s.VerifyCaptcha(ctx, p, ""))
	require.ErrorIs(t, s.VerifyCaptcha(ctx, p, ""), errSliderRequired)
	for _, kind := range []string{"wrong", "ip", "expired", "instant", "jump", "long"} {
		a = issue()
		bad, ip := a, "ip"
		switch kind {
		case "wrong":
			bad.X++
			bad.Track[3]++
		case "ip":
			ip = "foreign"
		case "expired":
			r.FastForward(challengeTTL)
		case "instant":
			bad.Duration = 179
		case "jump":
			bad.Track = []int{0, 0, bad.X, bad.X}
		case "long":
			bad.Track = make([]int, 301)
		}
		_, err := s.VerifySlider(ctx, ip, bad)
		require.ErrorIs(t, err, errSliderFailed, kind)
		_, err = s.VerifySlider(ctx, "ip", a)
		require.ErrorIs(t, err, errSliderFailed)
	}
}

func TestSliderLoginEscalates(t *testing.T) {
	s, r := testSlider(t)
	login := func(email, ip string) error {
		_, _, err := s.LoginWithCaptcha(context.Background(), email, "wrong", CaptchaProof{SecurityIP: ip}, "")
		return err
	}
	require.ErrorIs(t, login("A@example.com", "one"), ErrInvalidCredentials)
	require.ErrorIs(t, login("a@example.com", "one"), ErrInvalidCredentials)
	require.ErrorIs(t, login("A@example.com", "one"), errSliderRequired)
	require.ErrorIs(t, login("a@example.com", "two"), errSliderRequired)
	require.ErrorIs(t, login("other@example.com", "one"), errSliderRequired)
	r.FastForward(15 * time.Minute)
	require.ErrorIs(t, login("a@example.com", "one"), ErrInvalidCredentials)
	r.Close()
	require.ErrorIs(t, login("a@example.com", "one"), ErrServiceUnavailable)
}

func TestSliderDisabledAndLimited(t *testing.T) {
	s, _ := testSlider(t)
	ctx := context.Background()
	for range 20 {
		require.NoError(t, s.sliderAllowed(ctx, "ip", "challenge"))
	}
	require.Error(t, s.sliderAllowed(ctx, "ip", "challenge"))
	s.settingService = newAuthServiceForCaptchaTest(map[string]string{}, false, nil, nil).settingService
	_, err := s.NewSliderChallenge(ctx, "other")
	require.Error(t, err)
}

func TestSliderCutoutTextureAndContrast(t *testing.T) {
	decode := func(uri string) image.Image {
		data := strings.TrimPrefix(uri, "data:image/png;base64,")
		img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
		require.NoError(t, err)
		return img
	}
	centers := make(map[color.Color]bool)
	for n := range 32 {
		// Spread samples over sky and hills as well as random sun positions.
		x, y := 76+(n*53)%188, 8+(n*31)%96
		bg, piece, err := sliderImages(x, y)
		require.NoError(t, err)
		scene, original := decode(bg), decode(piece)
		centers[scene.At(x+21, y+27)] = true
		histogram := make(map[color.Color]int)
		var pixels, peak, contrast int
		for j := range sliderSize {
			for i := range sliderSize {
				// Below the rim, the piece still contains the unmodified scene.
				if sliderEdge(float64(i), float64(j)) > -2 {
					continue
				}
				c := scene.At(x+i, y+j)
				histogram[c]++
				peak = max(peak, histogram[c])
				pixels++
				contrast += int(color.GrayModel.Convert(original.At(i, j)).(color.Gray).Y) - int(color.GrayModel.Convert(c).(color.Gray).Y)
			}
		}
		require.Greater(t, len(histogram), 12)
		require.Less(t, peak*4, pixels, "cutout contains a large solid patch")
		require.GreaterOrEqual(t, contrast, 20*pixels, "cutout too close to underlying luminance")
	}
	require.Greater(t, len(centers), 12, "cutout center color repeats across images")
}
