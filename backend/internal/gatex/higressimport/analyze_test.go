package higressimport

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const (
	keyA = "sk-aaaaaaaaaaaaaaaa0001"
	keyB = "sk-bbbbbbbbbbbbbbbb0002"
	keyC = "sk-cccccccccccccccc0003"
	keyD = "sk-dddddddddddddddd0004"
	keyE = "sk-eeeeeeeeeeeeeeee0005"
	keyF = "sk-ffffffffffffffff0006"
	keyG = "sk-gggggggggggggggg0007"
)

func stagedByKey(rows []Row) map[string]StagedKey {
	out := map[string]StagedKey{}
	for _, k := range Analyze(rows, "") {
		out[k.Key] = k
	}
	return out
}

// One phone number is one member: the email is made from the phone number, the
// display name is the user name, and the key's models are the routes it is on.
func TestAnalyzeReadyKey(t *testing.T) {
	ks := stagedByKey([]Row{
		{Model: "qwen3", Consumer: "c-a", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001", Creator: "admin"},
		{Model: "deepseek-v3", Consumer: "c-a", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001", Creator: "admin"},
		{Model: "qwen3", Consumer: "c-a2", Key: keyB, User: "张三", Phone: "13800000001"},
		{Model: "deepseek-v3", Consumer: "c-a2", Key: keyB, User: "张三", Phone: "13800000001"},
	})
	a := ks[keyA]
	require.Equal(t, StatusReady, a.Status)
	require.Empty(t, a.Issues)
	require.Equal(t, "13800000001@139.com", a.Email)
	require.Equal(t, "张三", a.DisplayName)
	require.Equal(t, "质检应用", a.KeyName)
	require.Equal(t, []string{"deepseek-v3", "qwen3"}, a.Models)
	// The same person's second key reaches the same models: nothing to decide.
	// Without an application name the key is named after the consumer.
	require.Equal(t, StatusReady, ks[keyB].Status)
	require.Equal(t, "c-a2", ks[keyB].KeyName)
}

func TestAnalyzeFlags(t *testing.T) {
	ks := stagedByKey([]Row{
		// 李四 holds two keys that do not reach the same models.
		{Model: "qwen3", Key: keyA, User: "李四", Phone: "13800000002"},
		{Model: "qwen3", Key: keyB, User: "李四", Phone: "13800000002"},
		{Model: "deepseek-v3", Key: keyB, User: "李四", Phone: "13800000002"},
		// No user linked at all.
		{Model: "qwen3", Key: keyC},
		// A user name without a phone number; a phone number that is no mobile number.
		{Model: "qwen3", Key: keyD, User: "王五"},
		{Model: "qwen3", Key: keyE, User: "赵六", Phone: "0571-88888888"},
		// One key linked to two people.
		{Model: "qwen3", Key: keyF, User: "钱七", Phone: "13800000003"},
		{Model: "qwen3", Key: keyF, User: "孙八", Phone: "13800000004"},
		// Too short for a GateX key, and one phone number under two names.
		{Model: "qwen3", Key: "short-key", User: "周九", Phone: "13800000005"},
		{Model: "qwen3", Key: keyG, User: "吴十", Phone: "13800000005"},
	})
	for key, want := range map[string][]string{
		keyA:        {IssueScopeDiffers},
		keyB:        {IssueScopeDiffers},
		keyC:        {IssueNoUser},
		keyD:        {IssueNoPhone},
		keyE:        {IssueBadPhone},
		keyF:        {IssueMultiOwner},
		"short-key": {IssueBadKey, IssueNameConflict},
		keyG:        {IssueNameConflict},
	} {
		require.ElementsMatch(t, want, ks[key].Issues, key)
		require.Equal(t, StatusHold, ks[key].Status, key)
	}
	// What can be prefilled is: the administrator only has to decide.
	require.Equal(t, "13800000002@139.com", ks[keyA].Email)
	require.Empty(t, ks[keyC].Email)
	require.Empty(t, ks[keyD].Email)
	require.Equal(t, "王五", ks[keyD].DisplayName)
	require.Empty(t, ks[keyE].Email)
	require.Empty(t, ks[keyF].Email)
	require.Equal(t, "13800000003,13800000004", ks[keyF].Phone)
}

// The import's key rule is the one the key creation enforces.
func TestValidKeyMatchesCustomKeyRule(t *testing.T) {
	svc := &service.APIKeyService{}
	for _, v := range []string{keyA, "MM2.0123456789abcdef", "a_b-c.0123456789", "short.key", strings.Repeat("x", 128),
		strings.Repeat("x", 129), "sk-0123456789/abcdef", "sk-0123456789abcdef=", "sk-has space-0123456789"} {
		require.Equal(t, svc.ValidateCustomKey(v) == nil, ValidKey(v), v)
	}
	ready := Analyze([]Row{{Model: "qwen3", Key: "MM2.0123456789abcdef", User: "张三", Phone: "13800000001"}}, "")
	require.Equal(t, StatusReady, ready[0].Status)
}

func TestKeyNameIsCutToGateXLimitAndDomainIsConfigurable(t *testing.T) {
	ks := Analyze([]Row{{Model: "qwen3", App: strings.Repeat("长", 150), Key: keyA, User: "张三", Phone: "13800000001"}}, "example.com")
	require.Equal(t, strings.Repeat("长", 100), ks[0].KeyName)
	require.Equal(t, "13800000001@example.com", ks[0].Email)
}

func TestMaskKeyNeverShowsTheValue(t *testing.T) {
	require.Equal(t, "sk-a…0001", MaskKey(keyA))
	require.Equal(t, "****", MaskKey("short"))
}

// The query is the administrator's text: one SELECT, nothing that writes.
// Words inside comments, strings and quoted names decide nothing.
func TestCheckQuery(t *testing.T) {
	require.NoError(t, checkQuery(DefaultQuery))
	require.NoError(t, checkQuery("SELECT a AS 'update;', `delete` FROM t -- drop it\n WHERE deleted = 0 /* insert */;"))
	for _, bad := range []string{
		"", "SHOW TABLES", "SELECT 1; DROP TABLE t", "SELECT * FROM t INTO OUTFILE '/tmp/x'",
		"select 1 from t where id in (delete from t)", "/* select */ UPDATE t SET a = 1",
	} {
		var ie *InvalidError
		require.ErrorAs(t, checkQuery(bad), &ie, bad)
		require.Equal(t, "query", ie.Field)
	}
}

func TestConfigMerge(t *testing.T) {
	pw := "secret"
	in := ConfigInput{Host: " 10.0.0.8 ", Port: 3306, Username: "reader", Password: &pw, Database: "higress", TeamID: 4, GroupID: 2,
		ModelMap: map[string]string{" Qwen2.5-72B ": " qwen3.8-28b ", "deepseek-v3": ""}}
	c, err := defaultConfig().merge(in, false)
	require.NoError(t, err)
	require.Equal(t, "10.0.0.8", c.Host)
	require.Equal(t, DefaultQuery, c.Query)
	require.Equal(t, DefaultEmailDomain, c.EmailDomain)
	require.Equal(t, map[string]string{"qwen2.5-72b": "qwen3.8-28b", "deepseek-v3": ""}, c.ModelMap)

	// No password in the input keeps the stored one; the view never shows it.
	in.Password = nil
	kept, err := c.merge(in, false)
	require.NoError(t, err)
	require.Equal(t, "secret", kept.Password)
	require.True(t, kept.view(true).HasPassword)

	for field, mutate := range map[string]func(*ConfigInput){
		"host":         func(i *ConfigInput) { i.Host = "bad host" },
		"port":         func(i *ConfigInput) { i.Port = 0 },
		"username":     func(i *ConfigInput) { i.Username = " " },
		"database":     func(i *ConfigInput) { i.Database = "a/b" },
		"email_domain": func(i *ConfigInput) { i.EmailDomain = "nodot" },
		"query":        func(i *ConfigInput) { i.Query = "DELETE FROM t" },
		"team_id":      func(i *ConfigInput) { i.GroupID = 0 },
	} {
		bad := in
		mutate(&bad)
		_, err := c.merge(bad, false)
		var ie *InvalidError
		require.ErrorAs(t, err, &ie, field)
		require.Equal(t, field, ie.Field)
	}
	// A connection test needs no target team yet.
	noTarget := in
	noTarget.TeamID, noTarget.GroupID = 0, 0
	_, err = c.merge(noTarget, true)
	require.NoError(t, err)
}

type fakeRows struct {
	cols []string
	data [][]any
	i    int
}

func (r *fakeRows) Columns() ([]string, error) { return r.cols, nil }
func (r *fakeRows) Next() bool                 { r.i++; return r.i <= len(r.data) }
func (r *fakeRows) Err() error                 { return nil }
func (r *fakeRows) Scan(dest ...any) error {
	for i, d := range dest {
		sc, ok := d.(sql.Scanner)
		if !ok {
			return fmt.Errorf("column %d: not a scanner", i)
		}
		if err := sc.Scan(r.data[r.i-1][i]); err != nil {
			return err
		}
	}
	return nil
}

// The result is read by its column aliases, in any order; NULL is empty.
func TestScanRowsByAlias(t *testing.T) {
	rows, err := scanRows(&fakeRows{cols: []string{"号码", "用户名", "APIKey", "模型名称", "消费者名称", "应用名称", "创建人", "extra"}, data: [][]any{
		{"13800000001", "张三", keyA, "qwen3", "c-a", "质检应用", "admin", 1},
		{nil, nil, keyB, "qwen3", "c-b", nil, "admin", 2},
		{nil, nil, nil, "qwen3", "c-c", nil, "admin", 3}, // no key value: nothing to carry over
	}}, MaxRows)
	require.NoError(t, err)
	require.Equal(t, []Row{
		{Model: "qwen3", Consumer: "c-a", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001", Creator: "admin"},
		{Model: "qwen3", Consumer: "c-b", Key: keyB, Creator: "admin"},
	}, rows)

	_, err = scanRows(&fakeRows{cols: []string{"模型名称", "APIKey"}}, MaxRows)
	var se *SourceError
	require.ErrorAs(t, err, &se)
	require.Contains(t, se.Message, `"user"`)
}
