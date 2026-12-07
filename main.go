// genius-mcp-go: servidor MCP mínimo para ligar a um agente do Genius (ME).
//
// Rotas:
//
//	POST /mcp      endpoint MCP (Streamable HTTP, sem estado)
//	GET  /healthz  saúde, para o Railway
//
// Variáveis de ambiente:
//
//	PORT       porta HTTP (o Railway define sozinho; padrão 8080)
//	AUTH_MODE  "require" (padrão): exige Authorization: Bearer <token>
//	           "off": não exige token (só para teste local)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"genius-mcp-go/internal/token"
	"genius-mcp-go/internal/tools"
)

// version é preenchida no build (-ldflags "-X main.version=...").
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := envOr("PORT", "8080")
	authMode := envOr("AUTH_MODE", "require")

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           newMux(authMode, log),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Info("genius-mcp-go no ar", "porta", port, "auth_mode", authMode, "versao", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("servidor parou", "erro", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Info("encerrado")
}

func newMux(authMode string, log *slog.Logger) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "genius-mcp-go", Version: version}, nil)
	tools.Register(server, version)
	server.AddReceivingMiddleware(logTokenDiagnostico(log))

	var mcpHandler http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, Logger: log},
	)
	if authMode != "off" {
		mcpHandler = auth.RequireBearerToken(token.Verifier, &auth.RequireBearerTokenOptions{
			AllowMissingExpiration: true, // token opaco não tem exp
			ClockSkew:              time.Minute,
		})(mcpHandler)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","versao":"` + version + `"}`))
	})
	mux.Handle("/mcp", logRequests(mcpHandler, log))
	return mux
}

// logRequests registra método, status e duração. Nunca registra o token.
func logRequests(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info("mcp",
			"metodo", r.Method,
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
			"tem_token", r.Header.Get("Authorization") != "",
			"correlation_id", r.Header.Get("X-ME-CORRELATION-ID"),
		)
	})
}

// logTokenDiagnostico registra a linha "token_diagnostico" a cada chamada da
// tool quem_sou_eu: é o caminho garantido para ler os metadados do token no
// Railway, mesmo quando o modelo do Genius resume a resposta da tool.
//
// Só metadados técnicos. Nunca registra o token, um segmento dele, a
// assinatura, nem dado pessoal (sub, nome, e-mail).
func logTokenDiagnostico(log *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p.Name == tools.NomeQuemSouEu {
				var d token.Diagnostico
				correlationID := ""
				if extra := req.GetExtra(); extra != nil {
					d = token.Diagnosticar(extra.TokenInfo)
					correlationID = extra.Header.Get("X-ME-CORRELATION-ID")
				}
				formato, exp := d.Formato, ""
				if formato == "" {
					formato = "ausente" // chamada sem token (AUTH_MODE=off)
				}
				if !d.ExpiraEm.IsZero() {
					exp = d.ExpiraEm.UTC().Format(time.RFC3339)
				}
				aud := d.Audiencia
				if aud == nil {
					aud = []string{}
				}
				log.Info("token_diagnostico",
					"formato", formato,
					"iss", d.Emissor,
					"aud", aud,
					"azp", d.AZP,
					"client_id", d.ClientID,
					"alg", d.Algoritmo,
					"kid", d.KID,
					"typ", d.Typ,
					"exp", exp,
					"correlation_id", correlationID,
				)
			}
			return next(ctx, method, req)
		}
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush mantém o streaming (SSE) funcionando através do middleware.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
