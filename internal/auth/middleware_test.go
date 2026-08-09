package auth

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/sessions"
)

type countingSessionStore struct {
	sessions.Store
	getCount int32
}

func (s *countingSessionStore) Get(r *http.Request, name string) (*sessions.Session, error) {
	atomic.AddInt32(&s.getCount, 1)
	return s.Store.Get(r, name)
}

func (s *countingSessionStore) Calls() int32 {
	return atomic.LoadInt32(&s.getCount)
}

func TestSessionMiddlewareProvidesSessionInContext(t *testing.T) {
	baseStore := sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef"))
	wrappedStore := &countingSessionStore{Store: baseStore}

	request := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	response := httptest.NewRecorder()

	middleware := SessionMiddleware(wrappedStore, SessionCookieName)
	middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		session := SessionFromContext(r.Context())
		if session == nil {
			t.Fatal("session should be available in request context")
		}
	})).ServeHTTP(response, request)

	if got := wrappedStore.Calls(); got != 1 {
		t.Fatalf("expected store.Get once, got %d", got)
	}
}

func TestUserFromContextResolvesUserWithoutAdditionalSessionLookup(t *testing.T) {
	store := sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef"))
	wrappedStore := &countingSessionStore{Store: store}

	request := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	session, err := wrappedStore.Get(request, SessionCookieName)
	if err != nil {
		t.Fatalf("failed to initialize session: %v", err)
	}

	session.Values[sessionEmailKey] = "alexandr@example.net"
	session.Values[sessionNameKey] = "Alexandr"
	session.Values[sessionAllowedKey] = true
	session.Values[sessionExpiresKey] = time.Now().Add(time.Hour).Unix()
	session.Values[sessionRoleKey] = "admin"
	session.Values[sessionRolesKey] = []string{"admin"}
	session.Values[sessionTeamKey] = []string{"platform"}
	session.Values[sessionToolsKey] = []string{"mysql"}
	session.Values[sessionViewAllKey] = true

	responseWriter := httptest.NewRecorder()
	if err := session.Save(request, responseWriter); err != nil {
		t.Fatalf("failed to save session: %v", err)
	}

	authenticatedRequest := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	for _, cookie := range responseWriter.Result().Cookies() {
		authenticatedRequest.AddCookie(cookie)
	}

	manager := &Manager{
		store:        wrappedStore,
		rbacEnabled:  true,
		ownershipKey: "envpilot.io/team",
		sessionTTL:   time.Hour,
		rbacFile:     nil,
	}
	response := httptest.NewRecorder()
	atomic.StoreInt32(&wrappedStore.getCount, 0)
	middleware := SessionMiddleware(wrappedStore, SessionCookieName)
	handler := UserMiddleware(manager)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil {
			t.Fatal("expected user in context")
		}
		if user.Email != "alexandr@example.net" {
			t.Fatalf("unexpected user email: %q", user.Email)
		}
		if user.Role != "admin" {
			t.Fatalf("unexpected role: %q", user.Role)
		}
		if got := wrappedStore.Calls(); got != 1 {
			t.Fatalf("expected context-based lookup only, got %d store.Get calls", got)
		}

		// Ensure calling CurrentUser does not trigger another store.Get.
		contextUser, ok := manager.CurrentUser(r)
		if !ok || contextUser == nil {
			t.Fatal("expected current user from context")
		}
		if contextUser.Email != user.Email {
			t.Fatalf("expected same user, got %q", contextUser.Email)
		}
		if got := wrappedStore.Calls(); got != 1 {
			t.Fatalf("expected no additional session store reads, got %d", got)
		}
	}))
	middleware(handler).ServeHTTP(response, authenticatedRequest)
}
