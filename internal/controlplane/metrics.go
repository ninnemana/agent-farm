package controlplane

import (
	"errors"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Bounded result enum values for agentfarm_token_mint_total{result}.
const (
	TokenMintResultSuccess            = "success"
	TokenMintResultDenied             = "denied"
	TokenMintResultInvalid            = "invalid"
	TokenMintResultNotFound           = "not_found"
	TokenMintResultPreconditionFailed = "precondition_failed"
	TokenMintResultError              = "error"
)

var (
	tokenMintResultValues = []string{
		TokenMintResultSuccess,
		TokenMintResultDenied,
		TokenMintResultInvalid,
		TokenMintResultNotFound,
		TokenMintResultPreconditionFailed,
		TokenMintResultError,
	}

	tokenMintTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agentfarm_token_mint_total",
		Help: "Total number of sandbox and route token minting attempts partitioned by result.",
	}, []string{"result"})
)

func init() {
	prometheus.MustRegister(tokenMintTotal)
	initTokenMintSeries()
}

func initTokenMintSeries() {
	for _, r := range tokenMintResultValues {
		tokenMintTotal.WithLabelValues(r).Add(0)
	}
}

func normalizeTokenMintResult(result string) string {
	switch result {
	case TokenMintResultSuccess,
		TokenMintResultDenied,
		TokenMintResultInvalid,
		TokenMintResultNotFound,
		TokenMintResultPreconditionFailed,
		TokenMintResultError:
		return result
	default:
		return TokenMintResultError
	}
}

func tokenMintResult(err error) string {
	switch {
	case err == nil:
		return TokenMintResultSuccess
	case errors.Is(err, ErrPermissionDenied):
		return TokenMintResultDenied
	case errors.Is(err, ErrInvalidArgument):
		return TokenMintResultInvalid
	case errors.Is(err, ErrNotFound):
		return TokenMintResultNotFound
	case errors.Is(err, ErrFailedPrecondition):
		return TokenMintResultPreconditionFailed
	default:
		return TokenMintResultError
	}
}

// RecordTokenMint increments agentfarm_token_mint_total for a bounded result enum value.
func RecordTokenMint(result string) {
	tokenMintTotal.WithLabelValues(normalizeTokenMintResult(result)).Inc()
}

// MetricsHandler returns the Prometheus HTTP handler backed by the default registry.
func MetricsHandler() http.Handler {
	return promhttp.Handler()
}

func resetMetricsForTest() {
	tokenMintTotal.Reset()
	initTokenMintSeries()
}
