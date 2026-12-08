//go:build unit

package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
)

// The wire shape of GET /admin/catalog/serving: a group that is not there yet
// is null, lists are never null (the card reads them without guards), and a
// source keeps what the catalog read, empty strings included.
func TestCatalogServingDTO(t *testing.T) {
	raw, err := json.Marshal(toCatalogServing(&catalog.Serving{}))
	require.NoError(t, err)
	require.JSONEq(t, `{"group_id":null,"models":[]}`, string(raw))

	gid := int64(41)
	raw, err = json.Marshal(toCatalogServing(&catalog.Serving{GroupID: &gid, Models: []catalog.ServingModel{
		{ID: 3, Code: "glm-5.3", Platform: "openai", DisplayName: "GLM-5.3", Status: "published", PendingAction: "delist", LastPublishError: "upstream unavailable", Sources: []catalog.ServingSource{
			{AccountID: 14, AccountName: "glm-selfhost", ProviderKind: "self_hosted", UpstreamModel: "glm-5.3", Enabled: true, Applied: true},
			{AccountID: 5, ProviderKind: "", UpstreamModel: "zai-org/GLM-5.3", Enabled: false},
			{AccountID: 6, AccountName: "pool", ProviderKind: "vendor", UpstreamModel: "glm", Enabled: true, UnappliedReason: catalog.UnappliedNotInMapping},
		}},
		{ID: 4, Code: "glm-5.3-flash", Platform: "openai", Status: "published", PendingAction: "publish", PendingAccountIDs: []int64{14, 6}},
	}}))
	require.NoError(t, err)
	require.JSONEq(t, `{"group_id":41,"models":[
  {"id":3,"code":"glm-5.3","platform":"openai","display_name":"GLM-5.3","status":"published","pending_action":"delist","last_publish_error":"upstream unavailable","sources":[
    {"account_id":14,"account_name":"glm-selfhost","provider_kind":"self_hosted","vendor_name":"","upstream_model":"glm-5.3","enabled":true,"applied":true,"unapplied_reason":""},
    {"account_id":5,"account_name":"","provider_kind":"","vendor_name":"","upstream_model":"zai-org/GLM-5.3","enabled":false,"applied":false,"unapplied_reason":""},
    {"account_id":6,"account_name":"pool","provider_kind":"vendor","vendor_name":"","upstream_model":"glm","enabled":true,"applied":false,"unapplied_reason":"not_in_mapping"}],
   "pending_account_ids":[]},
  {"id":4,"code":"glm-5.3-flash","platform":"openai","display_name":"","status":"published","pending_action":"publish","last_publish_error":"","sources":[],
   "pending_account_ids":[14,6]}]}`, string(raw))
}
