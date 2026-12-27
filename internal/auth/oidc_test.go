package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// sanitizeReturnCases pairs each return parameter (as Query().Get hands it
// over, so already decoded once) with the path the callback redirects to.
var sanitizeReturnCases = []struct {
	group string
	cases []struct{ in, want string }
}{
	{"valid site paths", []struct{ in, want string }{
		{"/admin", "/admin"},
		{"/admin/articles/3", "/admin/articles/3"},
		{"/admin/articles/5?x=1&y=%2F", "/admin/articles/5?x=1&y=%2F"},
		{"/", "/"},
		{"/docs/gobspect/", "/docs/gobspect/"},
		{"/admin?next=//evil.example", "/admin?next=//evil.example"},
		{"/@evil.example", "/@evil.example"},
		{"/user@evil.example", "/user@evil.example"},
		{"/admin#frag", "/admin"},
	}},
	{"valid paths cleaned", []struct{ in, want string }{
		{"/.//evil.example", "/evil.example"},
		{"/..//evil.example", "/evil.example"},
		{"/admin/..//evil.example", "/evil.example"},
		{"/a/../../evil.example", "/evil.example"},
		{"/;//evil.example", "/;/evil.example"},
	}},
	{"valid paths escaped", []struct{ in, want string }{
		{"/ /evil.example", "/%20/evil.example"},
		{"/　/evil.example", "/%E3%80%80/evil.example"},
		{"/ /evil.example", "/%C2%A0/evil.example"},
		{"/／／evil.example", "/%EF%BC%8F%EF%BC%8Fevil.example"},
		{"/∕evil.example", "/%E2%88%95evil.example"},
	}},
	// Encoded once more than the query decoding undoes: url.Parse decodes
	// these again, so emitting the decoded path would put a backslash, a
	// slash or a control character back into the Location.
	{"valid paths encoded once more stay encoded", []struct{ in, want string }{
		{"/%5Cevil.example", "/%5Cevil.example"},
		{"/%5C%5Cevil.example", "/%5C%5Cevil.example"},
		{"/%5C/evil.example", "/%5C/evil.example"},
		{"/%2Fevil.example", "/%2Fevil.example"},
		{"/%2F/evil.example", "/%2F/evil.example"},
		{"/%2F%2Fevil.example", "/%2F%2Fevil.example"},
		{"/%09/evil.example", "/%09/evil.example"},
		{"/%0A/evil.example", "/%0A/evil.example"},
	}},
	{"invalid off-site or malformed", []struct{ in, want string }{
		{"", "/admin"},
		{"admin", "/admin"},
		{`/\evil.example/x`, "/admin"},
		{"/\t/evil.example/x", "/admin"},
		{"/\n/evil.example", "/admin"},
		{"/\r/evil.example", "/admin"},
		{"/./\\evil", "/admin"},
		{"/admin?q=\\x", "/admin"},
		{"\t//evil.example", "/admin"},
		{" //evil.example", "/admin"},
		{"//evil.example", "/admin"},
		{"///evil.example", "/admin"},
		{"//user@evil.example", "/admin"},
		{"https://evil.example/", "/admin"},
		{"HTTPS://evil.example", "/admin"},
		{"hTtP://evil.example", "/admin"},
		{"https:/evil.example", "/admin"},
		{`https:\\evil.example`, "/admin"},
		{"https:evil.example", "/admin"},
		{"javascript:alert(1)", "/admin"},
		{"JaVaScRiPt:alert(1)", "/admin"},
		{"／／evil.example", "/admin"},
		{"/\u0085/evil.example", "/admin"},
		{"/\x7f/evil.example", "/admin"},
		{"/\x00/evil.example", "/admin"},
		{"/%zz", "/admin"},
		{"/admin?q=a b", "/admin"},
	}},
}

func TestSanitizeReturn(t *testing.T) {
	t.Parallel()

	for _, g := range sanitizeReturnCases {
		t.Run(g.group, func(t *testing.T) {
			t.Parallel()
			for _, c := range g.cases {
				got := sanitizeReturn(c.in)
				assert.Equal(t, c.want, got, "%q", c.in)
				assertLocal(t, got, c.in)
				assert.Equal(t, got, sanitizeReturn(got), "sanitizing %q twice", c.in)
			}
		})
	}
}

func FuzzSanitizeReturn(f *testing.F) {
	for _, g := range sanitizeReturnCases {
		for _, c := range g.cases {
			f.Add(c.in)
		}
	}
	f.Fuzz(func(t *testing.T, in string) {
		got := sanitizeReturn(in)
		assertLocal(t, got, in)
		assert.Equal(t, got, sanitizeReturn(got), "sanitizing %q twice", in)
	})
}

// assertLocal checks the WHATWG URL condition under which a Location
// resolved against this site stays on it: the reference starts with one
// slash, the parser then sees no second slash or backslash (relative-slash
// state goes to path state), and nothing it strips or reads as a separator
// appears anywhere. It also checks the Location http.Redirect writes.
func assertLocal(t *testing.T, got, in string) {
	t.Helper()
	rec := httptest.NewRecorder()
	http.Redirect(rec, httptest.NewRequest(http.MethodGet, "/auth/callback", nil), got, http.StatusFound)
	for _, s := range []string{got, rec.Header().Get("Location")} {
		assert.True(t, strings.HasPrefix(s, "/"), "%q gave %q", in, s)
		if len(s) > 1 {
			assert.NotContains(t, `/\`, string(s[1]), "%q gave %q", in, s)
		}
		bad := strings.IndexFunc(s, func(r rune) bool { return r < 0x21 || r == 0x7f || r == '\\' })
		assert.Equal(t, -1, bad, "%q gave %q", in, s)
	}
}

// fakeIdP is an OIDC provider with discovery, a JWKS, and a token endpoint
// that checks the PKCE verifier and signs an id_token.
type fakeIdP struct {
	*httptest.Server
	clientID string
	groups   []string
	signer   jose.Signer

	mu    sync.Mutex
	codes map[string]string // authorization code -> PKCE challenge
}

func newFakeIdP(t *testing.T, clientID string, groups ...string) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	require.NoError(t, err)

	idp := &fakeIdP{clientID: clientID, groups: groups, signer: signer, codes: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                idp.URL,
			"authorization_endpoint":                idp.URL + "/authorize",
			"token_endpoint":                        idp.URL + "/token",
			"jwks_uri":                              idp.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "k1", Algorithm: string(jose.RS256), Use: "sig"},
		}})
	})
	mux.HandleFunc("POST /token", idp.token)
	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	return idp
}

// authorize stands in for the user signing in at the IdP: it reads the
// PKCE challenge from the authorization URL Begin redirected to and issues
// a one-time code bound to it.
func (idp *fakeIdP) authorize(t *testing.T, authURL string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, "S256", u.Query().Get("code_challenge_method"))
	return idp.issueCode(u.Query().Get("code_challenge"))
}

func (idp *fakeIdP) issueCode(challenge string) string {
	idp.mu.Lock()
	defer idp.mu.Unlock()
	code := rand.Text()
	idp.codes[code] = challenge
	return code
}

func (idp *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
		return
	}
	idp.mu.Lock()
	challenge, ok := idp.codes[r.Form.Get("code")]
	delete(idp.codes, r.Form.Get("code"))
	idp.mu.Unlock()
	if !ok || oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier")) != challenge {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	now := time.Now()
	claims, err := json.Marshal(map[string]any{
		"iss":                idp.URL,
		"sub":                "author-1",
		"aud":                idp.clientID,
		"iat":                now.Unix(),
		"exp":                now.Add(5 * time.Minute).Unix(),
		"preferred_username": "dan",
		"groups":             idp.groups,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	signed, err := idp.signer.Sign(claims)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idToken, err := signed.CompactSerialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"access_token": "at",
		"token_type":   "Bearer",
		"expires_in":   300,
		"id_token":     idToken,
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func newTestAuthenticator(t *testing.T, idp *fakeIdP) *Authenticator {
	t.Helper()
	a, err := New(Options{
		Issuer:       idp.URL,
		ClientID:     idp.clientID,
		ClientSecret: "secret",
		BaseURL:      "https://codepuke.example",
		Group:        "codepuke-authors",
		SessionKey:   testKey(t),
	})
	require.NoError(t, err)
	return a
}

// begin runs Begin and the IdP sign-in, returning the login cookie and the
// callback request the browser would make next.
func begin(t *testing.T, a *Authenticator, idp *fakeIdP, returnTo string) (*http.Cookie, *http.Request) {
	t.Helper()
	rec := httptest.NewRecorder()
	require.NoError(t, a.Begin(rec, httptest.NewRequest(http.MethodGet, "/auth/login", nil), returnTo))
	require.Equal(t, http.StatusFound, rec.Code)

	authURL := rec.Header().Get("Location")
	require.True(t, strings.HasPrefix(authURL, idp.URL+"/authorize?"), authURL)
	login := findCookie(t, rec.Result().Cookies(), loginCookie)

	code := idp.authorize(t, authURL)
	state := mustParse(t, authURL).Query().Get("state")
	return login, callback(login, code, state)
}

func callback(login *http.Cookie, code, state string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
	if login != nil {
		r.AddCookie(login)
	}
	return r
}

func findCookie(t *testing.T, cookies []*http.Cookie, name string) *http.Cookie {
	t.Helper()
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	require.Failf(t, "cookie not set", "%s in %v", name, cookies)
	return nil
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func TestBeginComplete(t *testing.T) {
	t.Parallel()
	idp := newFakeIdP(t, "codepuke", "codepuke-authors")
	a := newTestAuthenticator(t, idp)

	t.Run("valid round trip lands on the return path with a session", func(t *testing.T) {
		t.Parallel()
		_, cb := begin(t, a, idp, "/admin/articles/7?tab=preview")
		rec := httptest.NewRecorder()
		got, err := a.Complete(rec, cb)
		require.NoError(t, err)
		assert.Equal(t, "/admin/articles/7?tab=preview", got)

		cookies := rec.Result().Cookies()
		assert.Equal(t, -1, findCookie(t, cookies, loginCookie).MaxAge, "login cookie cleared")
		r := httptest.NewRequest(http.MethodGet, "/admin", nil)
		r.AddCookie(findCookie(t, cookies, sessionCookie))
		s, ok := a.ReadSession(r)
		require.True(t, ok)
		assert.Equal(t, "author-1", s.Subject)
		assert.Equal(t, "dan", s.Name)
		assert.True(t, s.InGroup("codepuke-authors"))
	})

	t.Run("valid off-site return lands on admin", func(t *testing.T) {
		t.Parallel()
		for _, ret := range []string{`/\evil.example/x`, "/\t/evil.example/x", "//evil.example"} {
			_, cb := begin(t, a, idp, ret)
			got, err := a.Complete(httptest.NewRecorder(), cb)
			require.NoError(t, err)
			assert.Equal(t, "/admin", got, "%q", ret)
		}
	})

	// A login cookie sealed before the return path was parsed (v0.1.2) can
	// still arrive at the callback during a rollout.
	t.Run("valid legacy login cookie with an off-site return lands on admin", func(t *testing.T) {
		t.Parallel()
		ls := loginState{
			State:    "legacy-state",
			Verifier: oauth2.GenerateVerifier(),
			Return:   `/\evil.example/x`,
			Expires:  time.Now().Add(loginTTL),
		}
		sealed, err := a.codec.Seal(ls)
		require.NoError(t, err)
		code := idp.issueCode(oauth2.S256ChallengeFromVerifier(ls.Verifier))

		got, err := a.Complete(httptest.NewRecorder(), callback(&http.Cookie{Name: loginCookie, Value: sealed}, code, ls.State))
		require.NoError(t, err)
		assert.Equal(t, "/admin", got)
	})

	t.Run("invalid state mismatch", func(t *testing.T) {
		t.Parallel()
		login, cb := begin(t, a, idp, "/admin")
		_, err := a.Complete(httptest.NewRecorder(), callback(login, cb.URL.Query().Get("code"), "forged"))
		assert.ErrorContains(t, err, "state mismatch")
	})

	t.Run("invalid expired login", func(t *testing.T) {
		t.Parallel()
		ls := loginState{State: "s", Verifier: oauth2.GenerateVerifier(), Return: "/admin", Expires: time.Now().Add(-time.Second)}
		sealed, err := a.codec.Seal(ls)
		require.NoError(t, err)
		code := idp.issueCode(oauth2.S256ChallengeFromVerifier(ls.Verifier))
		_, err = a.Complete(httptest.NewRecorder(), callback(&http.Cookie{Name: loginCookie, Value: sealed}, code, ls.State))
		assert.ErrorContains(t, err, "login expired")
	})

	t.Run("invalid no login cookie", func(t *testing.T) {
		t.Parallel()
		_, cb := begin(t, a, idp, "/admin")
		_, err := a.Complete(httptest.NewRecorder(), callback(nil, cb.URL.Query().Get("code"), cb.URL.Query().Get("state")))
		assert.ErrorContains(t, err, "no login in progress")
	})

	t.Run("invalid tampered login cookie", func(t *testing.T) {
		t.Parallel()
		login, cb := begin(t, a, idp, "/admin")
		forged := &http.Cookie{Name: loginCookie, Value: login.Value[:len(login.Value)-2] + "AA"}
		_, err := a.Complete(httptest.NewRecorder(), callback(forged, cb.URL.Query().Get("code"), cb.URL.Query().Get("state")))
		assert.ErrorIs(t, err, ErrBadToken)
	})

	t.Run("invalid verifier the code was not issued for", func(t *testing.T) {
		t.Parallel()
		login, _ := begin(t, a, idp, "/admin")
		var ls loginState
		require.NoError(t, a.codec.Open(login.Value, &ls))
		code := idp.issueCode(oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier()))
		_, err := a.Complete(httptest.NewRecorder(), callback(login, code, ls.State))
		assert.ErrorContains(t, err, "code exchange")
	})
}
