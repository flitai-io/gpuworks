package auditaccess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ParseVerifyCursor decodes a verification cursor ("<id>:<64-hex>") into the
// row id and 32-byte hash. An empty cursor returns (0, nil, nil).
func ParseVerifyCursor(cursor string) (uint64, []byte, error) {
	if cursor == "" {
		return 0, nil, nil
	}
	idText, hashHex, ok := strings.Cut(cursor, ":")
	if !ok || idText == "" || len(hashHex) != sha256.Size*2 {
		return 0, nil, messages.AuditFilterInvalid("cursor", "must be <id>:<64-hex-hash>", auditlog.ErrCursorInvalid)
	}
	id, err := strconv.ParseUint(idText, 10, 64)
	if err != nil || id == 0 {
		return 0, nil, messages.AuditFilterInvalid("cursor", "must have a positive row id", auditlog.ErrCursorInvalid)
	}
	hash, err := hex.DecodeString(hashHex)
	if err != nil || len(hash) != sha256.Size {
		return 0, nil, messages.AuditFilterInvalid("cursor", "must have a valid 32-byte hex hash", auditlog.ErrCursorInvalid)
	}
	return id, hash, nil
}

// FormatVerifyCursor encodes (id, hash) as a verification cursor.
func FormatVerifyCursor(id uint64, hash []byte) string {
	if id == 0 || len(hash) != sha256.Size {
		return ""
	}
	return strconv.FormatUint(id, 10) + ":" + hex.EncodeToString(hash)
}

// CheckVerifyLimit validates the per-call row limit for VerifyAuditChain.
func CheckVerifyLimit(limit, maxRows int) (int, error) {
	if limit < 0 || limit > maxRows {
		return 0, messages.AuditFilterInvalid("limit", fmt.Sprintf("must be between 1 and %d", maxRows), auditlog.ErrInvalidQuery)
	}
	if limit == 0 {
		return maxRows, nil
	}
	return limit, nil
}

// VerifyResultInput is auditlog.ChainCheck.
type VerifyResultInput = auditlog.ChainCheck

// Verify authorizes the caller (platform admin + audit.verify), parses cursor
// and limit, runs check, and returns the DTO together with startID and whether
// any break or failed anchor was found (for self-auditing).
func Verify(
	ctx context.Context,
	cursor string,
	limit, maxRows int,
	run func(ctx context.Context, afterID uint64, afterHash []byte, limit int) (VerifyResultInput, error),
) (res dto.AuditVerifyResult, startID uint64, broken bool, err error) {
	if err := CheckPlatformAction(ctx, auth.ActionAuditVerify, "audit_events"); err != nil {
		return res, 0, false, err
	}
	afterID, afterHash, err := ParseVerifyCursor(cursor)
	if err != nil {
		return res, 0, false, err
	}
	lim, err := CheckVerifyLimit(limit, maxRows)
	if err != nil {
		return res, 0, false, err
	}
	in, err := run(ctx, afterID, afterHash, lim)
	if err != nil {
		return res, 0, false, err
	}
	return BuildVerifyResult(in), in.StartID, len(in.Breaks) > 0 || len(in.FailedAnchors) > 0, nil
}

// VerifyAndAudit runs Verify and records the self-audit result via record.
func VerifyAndAudit(
	ctx context.Context,
	cursor string,
	limit, maxRows int,
	run func(ctx context.Context, afterID uint64, afterHash []byte, limit int) (VerifyResultInput, error),
	record func(ctx context.Context, startID uint64, result, code string),
) (dto.AuditVerifyResult, error) {
	res, startID, broken, err := Verify(ctx, cursor, limit, maxRows, run)
	if err != nil {
		return res, err
	}
	if record != nil {
		result, code := auditlog.ResultOK, ""
		if broken {
			result, code = auditlog.ResultFailed, messages.ErrorAuditChainBroken
		}
		record(ctx, startID, result, code)
	}
	return res, nil
}

// BuildVerifyResult builds a dto.AuditVerifyResult from raw check output.
func BuildVerifyResult(in VerifyResultInput) dto.AuditVerifyResult {
	broken := make([]dto.AuditChainBreak, len(in.Breaks))
	for i, id := range in.Breaks {
		broken[i] = dto.AuditChainBreak{Code: messages.ErrorAuditChainBroken, ID: id}
	}
	failedAnchors := in.FailedAnchors
	if failedAnchors == nil {
		failedAnchors = []uint64{}
	}
	out := dto.AuditVerifyResult{
		Checked:                  in.Checked,
		Done:                     in.Done,
		Broken:                   broken,
		TrimmedDuringVerify:      in.TrimmedUnverified,
		FailedAnchors:            failedAnchors,
		StartAnchorAction:        in.StartAnchorAction,
		StartAnchorRemainingRows: in.StartAnchorLeft,
	}
	if in.OldestAt > 0 {
		t := time.UnixMilli(in.OldestAt).UTC()
		out.OldestAt = &t
	}
	if in.StartAnchorAt > 0 {
		t := time.UnixMilli(in.StartAnchorAt).UTC()
		out.StartAnchorAt = &t
	}
	if in.LastID > 0 && len(in.LastHash) == sha256.Size {
		out.HeadID = in.LastID
		out.HeadHash = hex.EncodeToString(in.LastHash)
		if !in.Done {
			out.NextCursor = FormatVerifyCursor(in.LastID, in.LastHash)
		}
	}
	return out
}
