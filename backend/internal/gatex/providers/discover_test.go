//go:build unit

package providers

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeFetcher stands in for service.AccountTestService: it records the accounts
// it is asked about and answers with ids or an error.
type fakeFetcher struct {
	ids  []string
	err  error
	seen []*service.Account
	ctxs []context.Context
}

func (f *fakeFetcher) FetchUpstreamSupportedModels(ctx context.Context, a *service.Account) ([]string, error) {
	f.seen = append(f.seen, a)
	f.ctxs = append(f.ctxs, ctx)
	return f.ids, f.err
}

func newDiscoverFixture(t *testing.T, ids ...string) (*editFixture, *fakeFetcher) {
	f := newEditFixture(t, nil)
	ff := &fakeFetcher{ids: ids}
	f.svc.SetModelFetcher(ff)
	return f, ff
}

// A connection not saved yet is read from an in-memory account written the way a
// create writes its credentials: nothing is stored (the fake admin service fails
// any CreateAccount), no database is read, and the ids come back sorted and unique.
func TestDiscoverUnsavedConnection(t *testing.T) {
	f, ff := newDiscoverFixture(t, "b-model", "a-model", "b-model", " ", " c-model ")
	got, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{Platform: "openai", BaseURL: " https://api.tokengo.example/v1 ", APIKey: " sk-secret ", OpenAIProtocol: "chat_completions"})
	require.NoError(t, err)
	require.Equal(t, []string{"a-model", "b-model", "c-model"}, got)
	require.Len(t, ff.seen, 1)
	a := ff.seen[0]
	require.Equal(t, service.AccountTypeAPIKey, a.Type)
	require.Equal(t, "openai", a.Platform)
	require.Equal(t, "https://api.tokengo.example/v1", a.Credentials["base_url"])
	require.Equal(t, "sk-secret", a.Credentials["api_key"])
	require.Zero(t, a.ID)
	require.Equal(t, modeChatOnly, a.Extra[extraResponsesMode])
	require.Empty(t, f.accs.updates)
	require.NoError(t, f.mock.ExpectationsWereMet())

	dl, ok := ff.ctxs[0].Deadline()
	require.True(t, ok, "the request is bounded")
	require.NotZero(t, dl)
}

func TestDiscoverEmptyListIsEmptyNotNil(t *testing.T) {
	f, _ := newDiscoverFixture(t)
	got, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{Platform: "deepseek", BaseURL: "https://api.deepseek.com", APIKey: "k"})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)
}

func TestDiscoverChecksTheConnection(t *testing.T) {
	f, ff := newDiscoverFixture(t, "m")
	for _, tc := range []struct {
		name  string
		in    DiscoverInput
		field string
	}{
		{"no platform", DiscoverInput{BaseURL: "https://h", APIKey: "k"}, "platform"},
		{"unknown platform", DiscoverInput{Platform: "nope", BaseURL: "https://h", APIKey: "k"}, "platform"},
		{"no base url", DiscoverInput{Platform: "openai", APIKey: "k"}, "base_url"},
		{"bad base url", DiscoverInput{Platform: "openai", BaseURL: "ftp://h", APIKey: "k"}, "base_url"},
		{"credentials in url", DiscoverInput{Platform: "openai", BaseURL: "https://u:p@h", APIKey: "k"}, "base_url"},
		{"no key", DiscoverInput{Platform: "openai", BaseURL: "https://h"}, "api_key"},
		{"key with space", DiscoverInput{Platform: "openai", BaseURL: "https://h", APIKey: "a b"}, "api_key"},
		{"protocol off openai", DiscoverInput{Platform: "anthropic", BaseURL: "https://h", APIKey: "k", OpenAIProtocol: "responses"}, "openai_protocol"},
		{"unknown protocol", DiscoverInput{Platform: "openai", BaseURL: "https://h", APIKey: "k", OpenAIProtocol: "x"}, "openai_protocol"},
		{"negative id", DiscoverInput{AccountID: -1}, "account_id"},
		{"id with a connection", DiscoverInput{AccountID: 7, BaseURL: "https://h"}, "account_id"},
		{"id with a key", DiscoverInput{AccountID: 7, APIKey: "k"}, "account_id"},
	} {
		_, err := f.svc.DiscoverModels(context.Background(), tc.in)
		var ie *InputError
		require.ErrorIs(t, err, ErrInvalidInput, tc.name)
		require.ErrorAs(t, err, &ie, tc.name)
		require.Equal(t, tc.field, ie.Field, tc.name)
	}
	require.Empty(t, ff.seen, "a refused input makes no request")
}

// A saved provider is read from its account, stored key and address included.
func TestDiscoverSavedProvider(t *testing.T) {
	f, ff := newDiscoverFixture(t, "deepseek-chat", "deepseek-reasoner")
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	got, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{AccountID: 7})
	require.NoError(t, err)
	require.Equal(t, []string{"deepseek-chat", "deepseek-reasoner"}, got)
	require.Same(t, f.accs.acc, ff.seen[0])
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// An account without a provider row is no provider, and nobody asks its upstream.
func TestDiscoverNotAProvider(t *testing.T) {
	f, ff := newDiscoverFixture(t, "m")
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns))
	_, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{AccountID: 7})
	require.ErrorIs(t, err, ErrNotFound)

	f.mock.ExpectQuery(selectRow).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows(rowColumns).AddRow(int64(9), KindVendor, "v", "V", []byte(`[]`), "", RegionInternal, TierNormal, 0, 0, f.version, f.version))
	_, err = f.svc.DiscoverModels(context.Background(), DiscoverInput{AccountID: 9}) // a row, but the account is gone
	require.ErrorIs(t, err, ErrNotFound)
	require.Empty(t, ff.seen)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// A private deployment is refused by field, and nobody asks its upstream.
func TestDiscoverRefusesSelfHosted(t *testing.T) {
	f, ff := newDiscoverFixture(t, "m")
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns).AddRow(int64(7), KindSelfHosted, "", "", []byte(`[]`), "", RegionInternal, TierNormal, 0, 0, f.version, f.version))
	_, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{AccountID: 7})
	var ie *InputError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "account_id", ie.Field)
	require.Empty(t, ff.seen)
}

func TestDiscoverWithoutFetcher(t *testing.T) {
	f := newEditFixture(t, nil)
	_, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{Platform: "openai", BaseURL: "https://h", APIKey: "k"})
	require.ErrorIs(t, err, ErrDiscoverUnavailable)
}

// The upstream's failure becomes one of the discovery errors, and nothing of the
// original (it can carry the request URL, which for some platforms holds the key).
func TestDiscoverErrorMapping(t *testing.T) {
	const secret = "sk-very-secret"
	sync := func(kind service.UpstreamModelSyncErrorKind, status int, inner error) error {
		return &service.UpstreamModelSyncError{Kind: kind, Message: "m", StatusCode: status, Err: inner}
	}
	leaky := fmt.Errorf(`Get "https://h/v1beta/models?key=%s": dial tcp: 10.9.8.7 down`, secret)
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"unsupported platform", sync(service.UpstreamModelSyncErrorUnsupported, 0, nil), ErrDiscoverUnsupported},
		{"refused address", sync(service.UpstreamModelSyncErrorConfiguration, 0, leaky), ErrDiscoverConfig},
		{"401", sync(service.UpstreamModelSyncErrorUpstream, http.StatusUnauthorized, leaky), ErrDiscoverAuth},
		{"403", sync(service.UpstreamModelSyncErrorUpstream, http.StatusForbidden, leaky), ErrDiscoverAuth},
		{"404", sync(service.UpstreamModelSyncErrorUpstream, http.StatusNotFound, leaky), ErrDiscoverNoList},
		{"405", sync(service.UpstreamModelSyncErrorUpstream, http.StatusMethodNotAllowed, leaky), ErrDiscoverNoList},
		{"500", sync(service.UpstreamModelSyncErrorUpstream, http.StatusInternalServerError, leaky), ErrDiscoverUpstream},
		{"unreachable", sync(service.UpstreamModelSyncErrorUpstream, 0, leaky), ErrDiscoverUnreachable},
		{"timeout", sync(service.UpstreamModelSyncErrorUpstream, 0, fmt.Errorf("%w: %v", context.DeadlineExceeded, leaky)), ErrDiscoverTimeout},
		{"bare timeout", context.DeadlineExceeded, ErrDiscoverTimeout},
		{"internal", sync(service.UpstreamModelSyncErrorInternal, 0, leaky), ErrDiscoverUnreachable},
		{"plain error", leaky, ErrDiscoverUnreachable},
	} {
		f, ff := newDiscoverFixture(t)
		ff.err = tc.err
		_, err := f.svc.DiscoverModels(context.Background(), DiscoverInput{Platform: "gemini", BaseURL: "https://h", APIKey: secret})
		require.ErrorIs(t, err, tc.want, tc.name)
		require.NotContains(t, err.Error(), secret, tc.name)
		require.NotContains(t, err.Error(), "10.9.8.7", tc.name)
	}
}
