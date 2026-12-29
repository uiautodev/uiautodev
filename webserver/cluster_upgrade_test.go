package webserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/cluster"
)

func clusterUpgradeContext(req *http.Request) (echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	rec := httptest.NewRecorder()
	return e.NewContext(req, rec), rec
}

func TestClusterUpgradeHandlerTunnelRequest(t *testing.T) {
	quit := make(chan struct{}, 1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil)
	req = req.WithContext(cluster.WithTunnelRequest(req.Context()))
	c, rec := clusterUpgradeContext(req)
	require.NoError(t, clusterUpgradeHandler(ServerConfig{
		Audience: AudienceServer,
		Quit:     func() { quit <- struct{}{} },
	})(c))
	assert.Equal(t, http.StatusAccepted, rec.Code)
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Fatal("quit was not called")
	}
}

func TestClusterUpgradeHandlerAuthorization(t *testing.T) {
	t.Run("anonymous rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("admin token accepted", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "token:ci", Name: "CI", TokenRole: TokenRoleAdmin},
			Source:   AuthSourceToken,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusAccepted, rec.Code)
		select {
		case <-quit:
		case <-time.After(2 * time.Second):
			t.Fatal("quit was not called")
		}
	})

	t.Run("observer token rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "token:obs", Name: "Observer", TokenRole: TokenRoleObserver},
			Source:   AuthSourceToken,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("user token rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "token:user", Name: "User", TokenRole: TokenRoleUser},
			Source:   AuthSourceToken,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("user login rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "login:user", Name: "user", TokenRole: TokenRoleUser},
			Source:   AuthSourceLogin,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("admin login rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "login:admin", Name: "admin", TokenRole: TokenRoleAdmin},
			Source:   AuthSourceLogin,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("persisted user token rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity:  Identity{ID: "login:admin", Name: "admin", TokenRole: TokenRoleAdmin},
			Source:    AuthSourceToken,
			UserToken: "user-token",
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("observer login rejected", func(t *testing.T) {
		quit := make(chan struct{}, 1)
		c, rec := clusterUpgradeContext(httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil))
		c.Set(identityContextKey, &requestIdentity{
			Identity: Identity{ID: "login:viewer", Name: "viewer", TokenRole: TokenRoleObserver},
			Source:   AuthSourceLogin,
		})
		require.NoError(t, clusterUpgradeHandler(ServerConfig{
			Audience: AudienceServer,
			Quit:     func() { quit <- struct{}{} },
		})(c))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		select {
		case <-quit:
			t.Fatal("quit must not be called")
		case <-time.After(250 * time.Millisecond):
		}
	})
}

func TestClusterUpgradeRejectsRegularUserLoginOnServer(t *testing.T) {
	setupUpdateConfig(t)
	defer func() { managementAuthDisabled = false }()
	quit := make(chan struct{}, 1)
	e := CreateEchoServerWithConfig(ServerConfig{
		Audience:          AudienceServer,
		AuthUsers:         []string{"user:pass"},
		DisablePluginAuth: true,
		Quit:              func() { quit <- struct{}{} },
	})
	defer CloseCluster()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil)
	req.SetBasicAuth("user", "pass")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	select {
	case <-quit:
		t.Fatal("ordinary user login must not quit the server")
	case <-time.After(250 * time.Millisecond):
	}
}

func TestClusterUpgradeHandlerRejectsDesktopAndUnconfigured(t *testing.T) {
	for _, cfg := range []ServerConfig{
		{Audience: AudienceDesktop, Quit: func() {}},
		{Audience: AudienceServer},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", nil)
		req = req.WithContext(cluster.WithTunnelRequest(req.Context()))
		c, rec := clusterUpgradeContext(req)
		require.NoError(t, clusterUpgradeHandler(cfg)(c))
		assert.Equal(t, http.StatusConflict, rec.Code)
	}
}
