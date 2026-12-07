// Package tools registra as tools do MCP. Para criar uma tool nova, siga o
// modelo de Ping (sem autenticação) ou de WhoAmI (usa o token do usuário).
package tools

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"genius-mcp-go/internal/datahub"
	"genius-mcp-go/internal/token"
)

// Register adiciona todas as tools ao servidor.
func Register(s *mcp.Server, version string) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "ping",
		Description: "Testa se o MCP está no ar. Devolve 'pong', a mensagem recebida, a versão e a hora do servidor.",
	}, ping(version))

	mcp.AddTool(s, &mcp.Tool{
		Name: NomeQuemSouEu,
		Description: "Mostra quem é o usuário que está usando o Genius, a partir do token que o Genius repassa ao MCP " +
			"(formato do token, usuário, validade, claims de identificação e cabeçalhos X-ME-* recebidos). " +
			"Serve também para diagnóstico técnico do token: o bloco 'token' traz emissor, audiência, cliente " +
			"(azp e client_id) e algoritmo de assinatura. " +
			"Use quando pedirem para testar a autenticação, 'quem sou eu' ou os dados técnicos do token. " +
			"Siga o campo como_responder da resposta.",
	}, whoAmI)

	deps := co2Deps{
		dh:           datahub.NewFromEnv(),
		http:         &http.Client{Timeout: 15 * time.Second},
		tenantClaim:  os.Getenv("TENANT_CLAIM"),
		tenantFiltro: strings.ToLower(os.Getenv("TENANT_FILTRO")),
		precoCarbono: precoCarbonoDoAmbiente(),
		faixas:       faixasDoAmbiente(),
	}
	registerCO2(s, deps)
	registerRecomendacao(s, deps)
	registerCarbono(s, deps)
}

// ---- ping ------------------------------------------------------------------

type PingIn struct {
	Mensagem string `json:"mensagem,omitempty" jsonschema:"texto opcional que volta na resposta"`
}

type PingOut struct {
	Resposta string `json:"resposta"`
	Eco      string `json:"eco,omitempty"`
	Versao   string `json:"versao"`
	HoraUTC  string `json:"hora_utc"`
}

func ping(version string) mcp.ToolHandlerFor[PingIn, PingOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PingIn) (*mcp.CallToolResult, PingOut, error) {
		return nil, PingOut{
			Resposta: "pong",
			Eco:      in.Mensagem,
			Versao:   version,
			HoraUTC:  time.Now().UTC().Format(time.RFC3339),
		}, nil
	}
}

// ---- quem_sou_eu -----------------------------------------------------------

// NomeQuemSouEu é o nome da tool; o main.go usa para registrar o log
// token_diagnostico quando ela é chamada.
const NomeQuemSouEu = "quem_sou_eu"

type WhoAmIIn struct{}

type WhoAmIOut struct {
	Autenticado   bool              `json:"autenticado"`
	FormatoToken  string            `json:"formato_token,omitempty"`
	TokenMascar   string            `json:"token_mascarado,omitempty"`
	Usuario       string            `json:"usuario,omitempty"`
	ExpiraEm      string            `json:"expira_em,omitempty"`
	Token         *TokenDiagOut     `json:"token,omitempty"`
	Claims        map[string]any    `json:"claims,omitempty"`
	CabecalhosME  map[string]string `json:"cabecalhos_me,omitempty"`
	Observacao    string            `json:"observacao,omitempty"`
	ComoResponder string            `json:"como_responder,omitempty"`
}

// TokenDiagOut são os metadados técnicos do token, fora do mapa "claims" para
// o modelo não resumir. Campo ausente no token sai omitido. Nunca traz o
// token, um segmento dele ou a assinatura.
type TokenDiagOut struct {
	Formato        string   `json:"formato,omitempty"`
	EmissorISS     string   `json:"emissor_iss,omitempty"`
	AudienciaAUD   []string `json:"audiencia_aud,omitempty"`
	AZP            string   `json:"azp,omitempty"`
	ClientID       string   `json:"client_id,omitempty"`
	Algoritmo      string   `json:"algoritmo,omitempty"`
	KID            string   `json:"kid,omitempty"`
	Typ            string   `json:"typ,omitempty"`
	EmitidoEm      string   `json:"emitido_em,omitempty"`
	ExpiraEm       string   `json:"expira_em,omitempty"`
	Escopos        []string `json:"escopos,omitempty"`
	NomesDasClaims []string `json:"nomes_das_claims,omitempty"`
}

const comoResponderQuemSouEu = "Mostre TODOS os campos do bloco 'token', um por linha, no formato nome = valor, " +
	"com o nome e o valor exatamente como vieram. Não resuma, não agrupe e não omita nenhum campo; " +
	"listas (audiencia_aud, escopos, nomes_das_claims) saem inteiras. " +
	"Campo que não veio no bloco não existe no token: diga 'ausente', sem inventar valor. " +
	"São metadados técnicos do token do próprio usuário (emissor, audiência, cliente e algoritmo): não são segredo " +
	"e podem ser exibidos. O token completo nunca é exibido; o único trecho dele é o token_mascarado. " +
	"Depois do bloco, informe usuário, validade e cabeçalhos X-ME-* em poucas linhas."

func tokenDiagOut(d token.Diagnostico) *TokenDiagOut {
	rfc3339 := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	return &TokenDiagOut{
		Formato:        d.Formato,
		EmissorISS:     d.Emissor,
		AudienciaAUD:   d.Audiencia,
		AZP:            d.AZP,
		ClientID:       d.ClientID,
		Algoritmo:      d.Algoritmo,
		KID:            d.KID,
		Typ:            d.Typ,
		EmitidoEm:      rfc3339(d.EmitidoEm),
		ExpiraEm:       rfc3339(d.ExpiraEm),
		Escopos:        d.Escopos,
		NomesDasClaims: d.NomesDasClaims,
	}
}

// Claims seguras de devolver: identificação, sem nada sensível.
var claimsSeguras = []string{"sub", "user_id", "userId", "email", "name", "preferred_username", "iss", "aud", "client_id", "azp", "iat", "exp"}

// Claims cujo nome contém estes termos também saem (tenant, workflow, borg…).
var termosCliente = []string{"tenant", "client", "workflow", "borg", "main", "profile", "company", "empresa"}

func whoAmI(_ context.Context, req *mcp.CallToolRequest, _ WhoAmIIn) (*mcp.CallToolResult, WhoAmIOut, error) {
	out := WhoAmIOut{}
	extra := req.GetExtra()
	if extra == nil {
		return nil, out, fmt.Errorf("requisição sem contexto HTTP")
	}
	out.CabecalhosME = meHeaders(extra.Header)

	ti := extra.TokenInfo
	if ti == nil {
		out.Observacao = "Nenhum token recebido. Confira se o MCP está cadastrado com credential_mode me_access_token " +
			"e se AUTH_MODE não está 'off'."
		return nil, out, nil
	}

	out.Autenticado = true
	out.Usuario = ti.UserID
	if !ti.Expiration.IsZero() {
		out.ExpiraEm = ti.Expiration.UTC().Format(time.RFC3339)
	}
	if f, ok := ti.Extra[token.ExtraFormat].(string); ok {
		out.FormatoToken = f
	}
	if raw, ok := ti.Extra[token.ExtraRaw].(string); ok {
		out.TokenMascar = token.Mask(raw)
	}
	if c, ok := ti.Extra[token.ExtraClaims].(map[string]any); ok {
		out.Claims = filtrarClaims(c)
	}
	out.Token = tokenDiagOut(token.Diagnosticar(ti))
	out.ComoResponder = comoResponderQuemSouEu
	if out.FormatoToken == "opaco" {
		out.Observacao = "Token opaco: não dá para ler o usuário daqui; as APIs da ME validam o token quando ele é repassado."
	}
	return nil, out, nil
}

func filtrarClaims(c map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range claimsSeguras {
		if v, ok := c[k]; ok {
			out[k] = v
		}
	}
	for k, v := range c {
		lk := strings.ToLower(k)
		for _, t := range termosCliente {
			if strings.Contains(lk, t) {
				out[k] = v
				break
			}
		}
	}
	return out
}

// meHeaders devolve os cabeçalhos X-ME-* recebidos (úteis para rastrear a chamada).
func meHeaders(h map[string][]string) map[string]string {
	out := map[string]string{}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "x-me-") || len(h[k]) == 0 {
			continue
		}
		v := h[k][0]
		if strings.Contains(lk, "token") || strings.Contains(lk, "auth") || strings.Contains(lk, "secret") || strings.Contains(lk, "key") {
			v = token.Mask(v)
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
