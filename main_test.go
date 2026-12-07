package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// headerRT acrescenta cabeçalhos fixos a toda requisição, como o Genius faz.
type headerRT struct {
	h  http.Header
	rt http.RoundTripper
}

func (t headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.h {
		r.Header[k] = v
	}
	return t.rt.RoundTrip(r)
}

func fakeJWT(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]any{"alg": "none", "typ": "JWT"}) + "." + enc(claims) + ".assinatura"
}

func newTestServer(t *testing.T, authMode string) *httptest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts := httptest.NewServer(newMux(authMode, log))
	t.Cleanup(ts.Close)
	return ts
}

func connect(t *testing.T, url string, h http.Header) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "teste", Version: "0"}, nil)
	tr := &mcp.StreamableClientTransport{
		Endpoint:   url + "/mcp",
		HTTPClient: &http.Client{Transport: headerRT{h: h, rt: http.DefaultTransport}},
	}
	cs, err := client.Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callJSON(t *testing.T, cs *mcp.ClientSession, name string, args any) map[string]any {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("call %s devolveu erro: %+v", name, res.Content)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func TestHealthz(t *testing.T) {
	ts := newTestServer(t, "require")
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", err, resp)
	}
}

func TestSemTokenDa401(t *testing.T) {
	ts := newTestServer(t, "require")
	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401, veio %d", resp.StatusCode)
	}
}

func TestTokenExpiradoDa401(t *testing.T) {
	ts := newTestServer(t, "require")
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+fakeJWT(map[string]any{"sub": "x", "exp": time.Now().Add(-time.Hour).Unix()}))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401, veio %d", resp.StatusCode)
	}
}

func TestToolsComJWT(t *testing.T) {
	ts := newTestServer(t, "require")
	jwt := fakeJWT(map[string]any{
		"sub": "123", "email": "compradora@exemplo.com", "tenant_id": "1804160",
		"exp": time.Now().Add(time.Hour).Unix(), "segredo": "nao-deve-aparecer",
	})
	h := http.Header{}
	h.Set("Authorization", "Bearer "+jwt)
	h.Set("X-ME-CORRELATION-ID", "abc-123")
	cs := connect(t, ts.URL, h)

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range list.Tools {
		got[tl.Name] = true
	}
	if !got["ping"] || !got["quem_sou_eu"] {
		t.Fatalf("tools faltando: %v", got)
	}

	p := callJSON(t, cs, "ping", map[string]any{"mensagem": "oi"})
	if p["resposta"] != "pong" || p["eco"] != "oi" {
		t.Fatalf("ping: %v", p)
	}

	w := callJSON(t, cs, "quem_sou_eu", map[string]any{})
	if w["autenticado"] != true || w["formato_token"] != "jwt" || w["usuario"] != "123" {
		t.Fatalf("quem_sou_eu: %v", w)
	}
	claims := w["claims"].(map[string]any)
	if claims["tenant_id"] != "1804160" {
		t.Fatalf("tenant_id faltando: %v", claims)
	}
	if _, vazou := claims["segredo"]; vazou {
		t.Fatal("claim não listada vazou")
	}
	if strings.Contains(w["token_mascarado"].(string), jwt[10:30]) {
		t.Fatal("token não foi mascarado")
	}
	if w["cabecalhos_me"].(map[string]any)["X-Me-Correlation-Id"] != "abc-123" {
		t.Fatalf("cabeçalho X-ME faltando: %v", w["cabecalhos_me"])
	}
}

func TestTokenOpaco(t *testing.T) {
	ts := newTestServer(t, "require")
	h := http.Header{}
	h.Set("Authorization", "Bearer tokenopaco1234567890")
	cs := connect(t, ts.URL, h)
	w := callJSON(t, cs, "quem_sou_eu", map[string]any{})
	if w["formato_token"] != "opaco" || w["autenticado"] != true {
		t.Fatalf("opaco: %v", w)
	}
}

// ---- diagnóstico do token ---------------------------------------------------

const assinaturaTeste = "c2lnLXNlY3JldGEtZGUtdGVzdGU"

func jwtComCabecalho(header, claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(header) + "." + enc(claims) + "." + assinaturaTeste
}

// logBuffer é um destino de log seguro para escrita e leitura concorrentes.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// linha devolve a linha de log JSON com a mensagem pedida.
func (l *logBuffer) linha(t *testing.T, msg string) map[string]any {
	t.Helper()
	for _, ln := range strings.Split(l.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(ln), &m) == nil && m["msg"] == msg {
			return m
		}
	}
	t.Fatalf("log %q não encontrado em:\n%s", msg, l.String())
	return nil
}

// quemSouEu chama a tool com o token dado e devolve a saída estruturada, a
// resposta inteira em texto (para procurar vazamento) e o log do servidor.
func quemSouEu(t *testing.T, bearer string) (map[string]any, string, *logBuffer) {
	t.Helper()
	logs := &logBuffer{}
	ts := httptest.NewServer(newMux("require", slog.New(slog.NewJSONHandler(logs, nil))))
	t.Cleanup(ts.Close)

	h := http.Header{}
	h.Set("Authorization", "Bearer "+bearer)
	h.Set("X-ME-CORRELATION-ID", "corr-42")
	cs := connect(t, ts.URL, h)

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "quem_sou_eu", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("quem_sou_eu: %v %+v", err, res)
	}
	inteira, _ := json.Marshal(res)
	var out map[string]any
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	return out, string(inteira), logs
}

// semVazamento falha se o texto contém o token ou algum segmento inteiro dele.
func semVazamento(t *testing.T, onde, texto, bearer string) {
	t.Helper()
	if strings.Contains(texto, bearer) {
		t.Fatalf("%s contém o token completo", onde)
	}
	for i, s := range strings.Split(bearer, ".") {
		if len(strings.Split(bearer, ".")) == 3 && strings.Contains(texto, s) {
			t.Fatalf("%s contém o segmento %d do token", onde, i)
		}
	}
}

func TestQuemSouEuDiagnosticoDoToken(t *testing.T) {
	iat := time.Now().Add(-time.Minute).Unix()
	exp := time.Now().Add(time.Hour).Unix()
	jwt := jwtComCabecalho(
		map[string]any{"alg": "RS256", "kid": "chave-2026", "typ": "at+jwt"},
		map[string]any{
			"iss": "https://trunk.me.com.br/oauth", "aud": "genius-agents", "azp": "genius-web",
			"client_id": "cli-123", "iat": iat, "exp": exp, "scope": "openid perfil",
			"sub": "usuario-777", "email": "compradora@exemplo.com", "name": "Fulana de Tal",
		},
	)
	w, inteira, logs := quemSouEu(t, jwt)

	tk, ok := w["token"].(map[string]any)
	if !ok {
		t.Fatalf("bloco token ausente: %v", w)
	}
	want := map[string]any{
		"formato":       "jwt",
		"emissor_iss":   "https://trunk.me.com.br/oauth",
		"audiencia_aud": []any{"genius-agents"},
		"azp":           "genius-web",
		"client_id":     "cli-123",
		"algoritmo":     "RS256",
		"kid":           "chave-2026",
		"typ":           "at+jwt",
		"emitido_em":    time.Unix(iat, 0).UTC().Format(time.RFC3339),
		"expira_em":     time.Unix(exp, 0).UTC().Format(time.RFC3339),
		"escopos":       []any{"openid", "perfil"},
		"nomes_das_claims": []any{
			"aud", "azp", "client_id", "email", "exp", "iat", "iss", "name", "scope", "sub",
		},
	}
	if !reflect.DeepEqual(tk, want) {
		t.Fatalf("bloco token:\n veio     %v\n esperava %v", tk, want)
	}
	if cr, _ := w["como_responder"].(string); !strings.Contains(cr, "nome = valor") {
		t.Fatalf("como_responder sem a orientação: %q", cr)
	}
	semVazamento(t, "a saída", inteira, jwt)

	l := logs.linha(t, "token_diagnostico")
	wantLog := map[string]any{
		"formato": "jwt", "iss": "https://trunk.me.com.br/oauth", "aud": []any{"genius-agents"},
		"azp": "genius-web", "client_id": "cli-123", "alg": "RS256", "kid": "chave-2026", "typ": "at+jwt",
		"exp": time.Unix(exp, 0).UTC().Format(time.RFC3339), "correlation_id": "corr-42",
	}
	for k, v := range wantLog {
		if !reflect.DeepEqual(l[k], v) {
			t.Fatalf("log token_diagnostico[%s]: veio %v, esperava %v", k, l[k], v)
		}
	}
	// O log só tem os metadados listados (mais time, level e msg do slog).
	if len(l) != len(wantLog)+3 {
		t.Fatalf("log token_diagnostico com campo a mais: %v", l)
	}
	tudo := logs.String()
	semVazamento(t, "o log", tudo, jwt)
	for _, pessoal := range []string{"compradora@exemplo.com", "Fulana de Tal", "usuario-777"} {
		if strings.Contains(tudo, pessoal) {
			t.Fatalf("o log contém dado pessoal: %s", pessoal)
		}
	}
}

func TestQuemSouEuAudienciaComoLista(t *testing.T) {
	jwt := jwtComCabecalho(
		map[string]any{"alg": "ES256"},
		map[string]any{"sub": "1", "aud": []string{"genius-agents", "outra-api"}},
	)
	w, _, logs := quemSouEu(t, jwt)
	aud := []any{"genius-agents", "outra-api"}
	if got := w["token"].(map[string]any)["audiencia_aud"]; !reflect.DeepEqual(got, aud) {
		t.Fatalf("audiencia_aud: %v", got)
	}
	if got := logs.linha(t, "token_diagnostico")["aud"]; !reflect.DeepEqual(got, aud) {
		t.Fatalf("aud no log: %v", got)
	}
}

func TestQuemSouEuJWTSemIssNemAud(t *testing.T) {
	jwt := jwtComCabecalho(map[string]any{"alg": "HS256", "typ": "JWT"}, map[string]any{"sub": "1"})
	w, _, logs := quemSouEu(t, jwt)
	tk := w["token"].(map[string]any)
	want := map[string]any{
		"formato": "jwt", "algoritmo": "HS256", "typ": "JWT", "nomes_das_claims": []any{"sub"},
	}
	if !reflect.DeepEqual(tk, want) {
		t.Fatalf("campo ausente devia ser omitido:\n veio     %v\n esperava %v", tk, want)
	}
	l := logs.linha(t, "token_diagnostico")
	if l["iss"] != "" || !reflect.DeepEqual(l["aud"], []any{}) || l["exp"] != "" {
		t.Fatalf("log com valor inventado: %v", l)
	}
}

func TestQuemSouEuTokenOpacoSoTemFormato(t *testing.T) {
	const opaco = "tokenopaco1234567890"
	w, inteira, logs := quemSouEu(t, opaco)
	if tk := w["token"]; !reflect.DeepEqual(tk, map[string]any{"formato": "opaco"}) {
		t.Fatalf("bloco token do opaco: %v", tk)
	}
	semVazamento(t, "a saída", inteira, opaco)
	if l := logs.linha(t, "token_diagnostico"); l["formato"] != "opaco" || l["alg"] != "" {
		t.Fatalf("log do opaco: %v", l)
	}
	semVazamento(t, "o log", logs.String(), opaco)
}

func TestAuthOff(t *testing.T) {
	ts := newTestServer(t, "off")
	cs := connect(t, ts.URL, http.Header{})
	w := callJSON(t, cs, "quem_sou_eu", map[string]any{})
	if w["autenticado"] != false {
		t.Fatalf("auth off: %v", w)
	}
}
