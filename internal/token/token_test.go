package token

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func seg(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}

func jwt(header, claims map[string]any) string {
	return seg(header) + "." + seg(claims) + ".assinatura"
}

func diagnosticar(t *testing.T, raw string) Diagnostico {
	t.Helper()
	ti, err := Verifier(context.Background(), raw, nil)
	if err != nil {
		t.Fatalf("Verifier: %v", err)
	}
	return Diagnosticar(ti)
}

func TestCabecalhoDecodificado(t *testing.T) {
	raw := jwt(
		map[string]any{"alg": "RS256", "kid": "chave-1", "typ": "at+jwt", "x5c": []string{"nao-deve-sair"}},
		map[string]any{"sub": "1"},
	)
	ti, err := Verifier(context.Background(), raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := ti.Extra[ExtraHeader].(map[string]string)
	if !ok {
		t.Fatalf("ExtraHeader ausente: %v", ti.Extra)
	}
	want := map[string]string{"alg": "RS256", "kid": "chave-1", "typ": "at+jwt"}
	if !reflect.DeepEqual(h, want) {
		t.Fatalf("cabeçalho: veio %v, esperava %v", h, want)
	}
	d := Diagnosticar(ti)
	if d.Algoritmo != "RS256" || d.KID != "chave-1" || d.Typ != "at+jwt" {
		t.Fatalf("diagnóstico do cabeçalho: %+v", d)
	}
}

func TestCabecalhoIlegivelNaoRecusaOToken(t *testing.T) {
	raw := "%%%." + seg(map[string]any{"sub": "1", "iss": "emissor"}) + ".assinatura"
	d := diagnosticar(t, raw)
	if d.Formato != "jwt" || d.Emissor != "emissor" {
		t.Fatalf("payload devia ser lido: %+v", d)
	}
	if d.Algoritmo != "" || d.KID != "" || d.Typ != "" {
		t.Fatalf("cabeçalho ilegível devia sair vazio: %+v", d)
	}
}

func TestAudienciaComoStringEComoLista(t *testing.T) {
	h := map[string]any{"alg": "RS256"}

	d := diagnosticar(t, jwt(h, map[string]any{"aud": "genius-agents"}))
	if !reflect.DeepEqual(d.Audiencia, []string{"genius-agents"}) {
		t.Fatalf("aud string: %v", d.Audiencia)
	}

	d = diagnosticar(t, jwt(h, map[string]any{"aud": []string{"genius-agents", "outra"}}))
	if !reflect.DeepEqual(d.Audiencia, []string{"genius-agents", "outra"}) {
		t.Fatalf("aud lista: %v", d.Audiencia)
	}
}

func TestDiagnosticoCompleto(t *testing.T) {
	iat := time.Now().Add(-time.Minute).Unix()
	exp := time.Now().Add(time.Hour).Unix()
	d := diagnosticar(t, jwt(
		map[string]any{"alg": "RS256", "kid": "k", "typ": "JWT"},
		map[string]any{
			"iss": "https://trunk.me.com.br/oauth", "aud": "genius-agents", "azp": "genius",
			"client_id": "cli", "iat": iat, "exp": exp, "scope": "openid perfil", "sub": "1",
		},
	))
	if d.Emissor != "https://trunk.me.com.br/oauth" || d.AZP != "genius" || d.ClientID != "cli" {
		t.Fatalf("identificação: %+v", d)
	}
	if d.EmitidoEm.Unix() != iat || d.ExpiraEm.Unix() != exp {
		t.Fatalf("datas: %+v", d)
	}
	if !reflect.DeepEqual(d.Escopos, []string{"openid", "perfil"}) {
		t.Fatalf("escopos: %v", d.Escopos)
	}
	nomes := []string{"aud", "azp", "client_id", "exp", "iat", "iss", "scope", "sub"}
	if !reflect.DeepEqual(d.NomesDasClaims, nomes) {
		t.Fatalf("nomes das claims: %v", d.NomesDasClaims)
	}
}

func TestJWTSemIssNemAud(t *testing.T) {
	d := diagnosticar(t, jwt(map[string]any{"alg": "HS256"}, map[string]any{"sub": "1"}))
	if d.Emissor != "" || d.Audiencia != nil || d.AZP != "" || d.ClientID != "" {
		t.Fatalf("campo ausente devia sair vazio: %+v", d)
	}
	if !d.EmitidoEm.IsZero() || !d.ExpiraEm.IsZero() {
		t.Fatalf("datas ausentes deviam sair zeradas: %+v", d)
	}
}

func TestTokenOpacoSoTemFormato(t *testing.T) {
	d := diagnosticar(t, "tokenopaco1234567890")
	if !reflect.DeepEqual(d, Diagnostico{Formato: "opaco"}) {
		t.Fatalf("opaco: %+v", d)
	}
}
