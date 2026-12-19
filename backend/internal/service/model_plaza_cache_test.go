//go:build unit

package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type modelPlazaCreateAccountRepo struct{ AccountRepository }

func (modelPlazaCreateAccountRepo) Create(context.Context, *Account) error { return nil }

func TestModelPlazaMutationServicesInvalidateRegisteredCache(t *testing.T) {
	for _, name := range []string{"settings", "group", "account"} {
		t.Run(name, func(t *testing.T) {
			var invalidations atomic.Int32
			handle := NewModelPlazaCache()
			handle.SetOnInvalidate(func() { invalidations.Add(1) })
			RegisterModelPlazaCache(handle)
			t.Cleanup(func() { RegisterModelPlazaCache(nil) })

			var err error
			switch name {
			case "settings":
				err = NewSettingService(&settingUpdateRepoStub{}, &config.Config{}).UpdateSettings(context.Background(), &SystemSettings{
					ModelPlazaEnabled: true,
				})
			case "group":
				_, err = NewGroupService(&stubGroupRepoForAvailable{}, nil).Create(context.Background(), CreateGroupRequest{
					Name: "plaza-cache-test", RateMultiplier: 1,
				})
			case "account":
				_, err = NewAccountService(modelPlazaCreateAccountRepo{}, nil, nil).Create(context.Background(), CreateAccountRequest{
					Name: "plaza-cache-test", Platform: PlatformAnthropic, Type: AccountTypeOAuth,
				})
			}

			require.NoError(t, err)
			require.EqualValues(t, 1, invalidations.Load())
		})
	}
}
