package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pumpflow/internal/meter"
)

func TestMeterFailuresExposeOnlySafeValidationErrors(t *testing.T) {
	_, validation := meter.ParseLitres("-1")
	tests := []struct {
		name string
		err  error
		code int
		want string
	}{
		{"validation", fmt.Errorf("wrapped: %w", validation), http.StatusBadRequest, validation.Error()},
		{"unexpected", errors.New("private database host and credentials"), http.StatusInternalServerError, "operation could not be completed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			operationFailure(w, test.err)
			if w.Code != test.code || !strings.Contains(w.Body.String(), test.want) || strings.Contains(w.Body.String(), "private database") {
				t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
