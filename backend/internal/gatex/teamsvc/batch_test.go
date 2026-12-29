//go:build integration

package teamsvc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

func TestPrecheckAndMoveMembers(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	src := e.team(e.root, "aistack")
	dstOK := e.team(e.root, "aic")
	dstNarrow := e.team(e.root, "gov")

	gPub := e.group("gatex-public")
	gExcl := e.group("claude-exclusive")
	e.grant(src, gPub, gExcl)
	e.grant(dstOK, gPub, gExcl)
	e.grant(dstNarrow, gPub)

	_, mPass := e.memberEmail(src, "pass@x.com", domain.RoleTeamMember)
	_, mMissing := e.memberEmail(src, "missing@x.com", domain.RoleTeamAdmin)
	_, mConflict := e.memberEmail(src, "conflict@x.com", domain.RoleTeamMember)
	_, _ = e.memberEmail(dstNarrow, "conflict@x.com", domain.RoleTeamMember)

	_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name, status, group_id) VALUES ($1, 'sk-excl-key-00000001', 'erp-prod-key', 'active', $2)`,
		mMissing.NativeUserID, gExcl)
	require.NoError(t, err)
	_, err = e.db.Exec(`INSERT INTO api_keys (user_id, key, name, status, group_id) VALUES ($1, 'sk-pub-key-000000002', 'dev-key', 'active', $2)`,
		mPass.NativeUserID, gPub)
	require.NoError(t, err)

	// Team admin is denied.
	_, err = e.svc.PrecheckMoveMembers(bg, e.actor(mMissing), teamsvc.MoveMembersInput{
		MemberIDs: []int64{mPass.ID}, TargetTeamID: dstOK.ID,
	})
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)

	// Precheck against dstNarrow blocks missing group & existing record.
	pre, err := e.svc.PrecheckMoveMembers(bg, e.rootAdm, teamsvc.MoveMembersInput{
		MemberIDs: []int64{mPass.ID, mMissing.ID, mConflict.ID}, TargetTeamID: dstNarrow.ID, RolePolicy: "keep",
	})
	require.NoError(t, err)
	require.Equal(t, 1, pre.PassCount)
	require.Equal(t, 2, pre.BlockCount)
	require.True(t, pre.Items[0].OK)
	require.Equal(t, "missing_groups", pre.Items[1].BlockCode)
	require.Len(t, pre.Items[1].MissingGroups, 1)
	require.Contains(t, pre.Items[1].MissingGroups[0].GroupName, "claude-exclusive")
	require.Equal(t, []string{"erp-prod-key"}, pre.Items[1].MissingGroups[0].KeyNames)
	require.Equal(t, "already_member", pre.Items[2].BlockCode)

	// BatchMoveMembers moves passing member and reports blocked ones without rolling back.
	e.fund(mPass.NativeUserID, 123.45)
	res, err := e.svc.BatchMoveMembers(bg, e.rootAdm, teamsvc.MoveMembersInput{
		MemberIDs: []int64{mPass.ID, mMissing.ID}, TargetTeamID: dstNarrow.ID, RolePolicy: domain.RoleTeamAdmin,
	})
	require.NoError(t, err)
	require.Len(t, res.Succeeded, 1)
	require.Equal(t, mPass.ID, res.Succeeded[0].MemberID)
	require.Len(t, res.Failed, 1)
	require.Equal(t, "missing_groups", res.Failed[0].Code)

	moved := e.detail(mPass.ID)
	require.Equal(t, dstNarrow.ID, moved.TeamID)
	require.Equal(t, domain.RoleTeamAdmin, moved.Role)
	require.InDelta(t, 123.45, e.balance(mPass.NativeUserID), 1e-6)
	require.Equal(t, "gov-pass@x.com", e.upstream(mPass.NativeUserID).Email)
	require.Equal(t, src.ID, e.detail(mMissing.ID).TeamID)
}

func TestBatchMintAndTransferGrant(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	team := e.team(e.root, "biz")
	_, adminMD := e.memberEmail(team, "mgr@x.com", domain.RoleTeamAdmin)
	_, m1 := e.memberEmail(team, "u1@x.com", domain.RoleTeamMember)
	_, m2 := e.memberEmail(team, "u2@x.com", domain.RoleTeamMember)
	_, mOff := e.memberEmail(team, "off@x.com", domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, mOff.ID, domain.StatusDisabled))

	// BatchMint is platform-only.
	_, err := e.svc.BatchMint(bg, e.actor(adminMD), teamsvc.BatchMintInput{
		MemberIDs: []int64{m1.ID}, Amount: 100, Notes: "nope",
	})
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)

	// BatchMint skips disabled member and is replay-safe with IdempotencyKey.
	mintRes, err := e.svc.BatchMint(bg, e.rootAdm, teamsvc.BatchMintInput{
		MemberIDs: []int64{m1.ID, m2.ID, mOff.ID}, Amount: 500, Notes: "Q1 budget", IdempotencyKey: "batch-mint-1",
	})
	require.NoError(t, err)
	require.Len(t, mintRes.Succeeded, 2)
	require.Len(t, mintRes.Skipped, 1)
	require.Equal(t, "member_disabled", mintRes.Skipped[0].Code)
	require.InDelta(t, 500, e.balance(m1.NativeUserID), 1e-6)
	require.InDelta(t, 500, e.balance(m2.NativeUserID), 1e-6)
	require.Zero(t, e.balance(mOff.NativeUserID))

	// Replay with same key does not mint again.
	mintReplay, err := e.svc.BatchMint(bg, e.rootAdm, teamsvc.BatchMintInput{
		MemberIDs: []int64{m1.ID, m2.ID, mOff.ID}, Amount: 500, Notes: "Q1 budget", IdempotencyKey: "batch-mint-1",
	})
	require.NoError(t, err)
	require.Len(t, mintReplay.Succeeded, 2)
	require.InDelta(t, 500, e.balance(m1.NativeUserID), 1e-6)

	// Team admin insufficient balance pre-blocks cleanly without draining.
	e.fund(adminMD.NativeUserID, 350)
	_, err = e.svc.BatchTransferGrant(bg, e.actor(adminMD), teamsvc.BatchTransferInput{
		MemberIDs: []int64{m1.ID, m2.ID, mOff.ID}, Amount: 200, Notes: "project alloc", IdempotencyKey: "tr-1",
	})
	require.ErrorIs(t, err, teamsvc.ErrInsufficientBalance)
	require.InDelta(t, 350, e.balance(adminMD.NativeUserID), 1e-6)

	// Lower amount succeeds for active members and skips disabled.
	trRes, err := e.svc.BatchTransferGrant(bg, e.actor(adminMD), teamsvc.BatchTransferInput{
		MemberIDs: []int64{m1.ID, m2.ID, mOff.ID}, Amount: 150, Notes: "project alloc", IdempotencyKey: "tr-2",
	})
	require.NoError(t, err)
	require.Len(t, trRes.Succeeded, 2)
	require.Len(t, trRes.Skipped, 1)
	require.InDelta(t, 50, e.balance(adminMD.NativeUserID), 1e-6)
	require.InDelta(t, 650, e.balance(m1.NativeUserID), 1e-6)
	require.InDelta(t, 650, e.balance(m2.NativeUserID), 1e-6)
}

func TestBatchSetLimitsAndStatusAndActiveKeys(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	team := e.team(e.root, "ops")
	_, m1 := e.memberEmail(team, "l1@x.com", domain.RoleTeamMember)
	_, m2 := e.memberEmail(team, "l2@x.com", domain.RoleTeamMember)

	conc := 25
	rpm := 0
	res, err := e.svc.BatchSetLimits(bg, e.rootAdm, teamsvc.BatchLimitsInput{
		MemberIDs: []int64{m1.ID, m2.ID}, Concurrency: &conc, RPMLimit: &rpm,
	})
	require.NoError(t, err)
	require.Len(t, res.Succeeded, 2)
	require.Equal(t, 25, e.upstream(m1.NativeUserID).Concurrency)
	require.Equal(t, 0, e.upstream(m1.NativeUserID).RPMLimit)

	// Repeating identical values skips as no_change.
	res2, err := e.svc.BatchSetLimits(bg, e.rootAdm, teamsvc.BatchLimitsInput{
		MemberIDs: []int64{m1.ID, m2.ID}, Concurrency: &conc, RPMLimit: &rpm,
	})
	require.NoError(t, err)
	require.Empty(t, res2.Succeeded)
	require.Len(t, res2.Skipped, 2)
	require.Equal(t, "no_change", res2.Skipped[0].Code)

	// Disable m1 first, then batch-disable both: m1 skipped, m2 disabled.
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m1.ID, domain.StatusDisabled))
	stRes, err := e.svc.BatchSetStatus(bg, e.rootAdm, teamsvc.BatchStatusInput{
		MemberIDs: []int64{m1.ID, m2.ID}, Status: domain.StatusDisabled,
	})
	require.NoError(t, err)
	require.Len(t, stRes.Succeeded, 1)
	require.Equal(t, m2.ID, stRes.Succeeded[0].MemberID)
	require.Len(t, stRes.Skipped, 1)
	require.Equal(t, m1.ID, stRes.Skipped[0].MemberID)

	// ActiveKeysForMembers returns masked-free brief metadata for active keys.
	_, err = e.db.Exec(`INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, 'sk-key-for-preview-01', 'prod-preview-key', 'active')`, m2.NativeUserID)
	require.NoError(t, err)
	keys, err := e.svc.ActiveKeysForMembers(bg, e.rootAdm, []int64{m1.ID, m2.ID})
	require.NoError(t, err)
	require.Empty(t, keys[m1.ID])
	require.Len(t, keys[m2.ID], 1)
	require.Equal(t, "prod-preview-key", keys[m2.ID][0].Name)
}
