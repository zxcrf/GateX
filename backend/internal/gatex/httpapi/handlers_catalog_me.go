package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

type ownCatalogResponse struct {
	Items          []catalog.CallableModel `json:"items"`
	RateMultiplier float64                 `json:"rate_multiplier"`
}

// ownCatalogModels is GET /team/me/catalog (every authenticated team identity):
// returns the published catalog models the caller may invoke, independent of
// upstream's model_plaza_enabled switch.
func (a *API) ownCatalogModels(c *gin.Context) {
	s := scopeOf(c)
	if s.Detail == nil {
		failReason(c, http.StatusUnauthorized, "UNAUTHORIZED", "authorization required")
		return
	}
	items, rate, err := a.d.Catalog.ListCallable(c.Request.Context(), s.Detail.ID, s.Detail.NativeUserID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	if items == nil {
		items = []catalog.CallableModel{}
	}
	response.Success(c, ownCatalogResponse{
		Items:          items,
		RateMultiplier: rate,
	})
}
