"""Prove that selected regressions fail their intended assertion."""

import json
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
# Each replacement must match once. A compile failure, skip or unrelated failure
# is never evidence that the regression was detected.
CASES = [
    ("actioncable/channel.go", "TestStreamSchedule", "case <-e.source.Done():", "case <-context.WithoutCancel(e.source).Done():", "reached writer"),
    ("internal/sim/schedule.go", "TestReplayAndShrink", "failure != nil && kind == invariant", 'failure != nil && kind != ""', "wrong replay diagnostic"),
    ("tools/testlog/layouts_test.go", "TestVerificationContracts", "got := layoutFields(t, file, name)", "got := layoutFields(t, file, name); slices.Reverse(got)", "cable/messages.go Message field order changed from"),
    ("examples/campfire/web/controllers/navigation.go", "TestValidationMessage", "return known.Error(), true", "return err.Error(), true", "private detail:"),
    ("examples/campfire/web/controllers/navigation.go", "TestInvalidInput", "err != nil && !report.Single(err)", "err != nil && false", "lost cleanup error"),
    ("cmd/grail/new.go", "TestCompactSkeleton", '"compact": true', '"compact": false', "unexpected compact records"),
    ("examples/sqlite/sheet.go", "TestLabelSheetFailures", 'http.Error(w, "Unable to render labels.",', 'http.Error(w, page.String()+"Unable to render labels.",', "printed a partial sheet or private error"),
    ("web/session_cookie.go", "TestSessionCookie", "SameSite: http.SameSiteLaxMode", "SameSite: http.SameSiteStrictMode", "incorrect host cookie attributes"),
    ("web/error_pages.go", "TestErrorPageDelivery", "n != len(page)", "n > len(page)", "error page delivery reports"),
    ("web/upload.go", "TestMultipartCleanupFailure", "defer free()", "if r.MultipartForm == nil { defer free() }", "failed cleanup kept the upload slot"),
    ("record/sqlite/backup.go", "TestBackupFaults", "errtree.Append(&failure, os.Remove", "errtree.Append(new(error), os.Remove", "lost backup failure or cleanup cause"),
    ("internal/testdb/postgres.go", "TestAdvisoryCleanup", "unlockErr == nil && !unlocked", "unlockErr != nil && !unlocked", "missing unlock was hidden"),
    ("internal/testdb/postgres.go", "TestMigrationKeyWrites", "if n != len(part) {", "if n > len(part) {", "produced a partial migration key"),
    ("job/admin_postgres.go", "TestDispatchShutdown", "errtree.Only(err, context.Canceled)", "(errtree.Only(err, context.Canceled) || errors.Is(err, context.Canceled))", "events [], want [dispatch_scheduled]"),
    ("cache/sqlite.go", "TestSQLiteBatchCleanup", "errtree.Append(&failure, stmt.Close())", "errtree.Append(new(error), stmt.Close())", "statement cleanup was lost"),
    ("internal/errtree/cleanup.go", "TestCleanupCauses", "errors.Join(*result, cleanup)", "errors.Join(*result, nil)", "cleanup hid an independent cause"),
    ("internal/sqlrow/rollback.go", "TestRollbackReply", "OpErr: *result,", "OpErr: nil,", "lost rollback isolation"),
    ("testdb/queries.go", "TestSQLiteQueries", 'tx.observe("ROLLBACK")', 'tx.observe("COMMIT")', "transaction statements"),
    ("examples/campfire/imports/archive.go", "TestArchiveBounds", "err != nil || closeErr != nil", "err != nil || false && closeErr != nil", "failed close returned"),
    ("internal/testcases/cleanup.go", "TestFixtureWrite", "n != len(body)", "n > len(body)", "partial write lost its cause"),
    ("migrate/sqlite.go", "TestSQLiteRollbackScope", "OpErr: *result,", "OpErr: nil,", "rollback was hidden by the step error"),
    ("migrate/migrate.go", "TestSQLiteMigrationProgress", "n != len(line)", "n > len(line)", "missing short write"),
    ("migrate/migrate.go", "TestPostgresMigrationProgress", "if log == nil {", "if true || log == nil {", "missing post-commit progress error"),
    ("record/core/write.go", "TestEditorSchedule", "return row, ErrStale", "return row, err", "write: step"),
    ("job/queue_postgres.go", "TestConcurrencyAdmission", "c.digest(queue), c.Limit,", "c.digest(queue), c.Limit+1,", "admission counts"),
    ("web/csrf.go", "TestMaskedSessionToken", 'again.", http.StatusForbidden', 'again.", http.StatusBadRequest', "got 400 want 403"),
    ("actioncable/server.go", "TestOriginAndProtocol", 'http.Error(w, "Forbidden", http.StatusForbidden)', 'http.Error(w, "Forbidden", http.StatusBadRequest)', "400 Bad Request"),
    ("storage/disk.go", "TestDiskNames", "return false, fs.ErrInvalid", "return false, fs.ErrPermission", 'name "": permission denied'),
    ("richtext/content.go", "TestDisplayWith", "w.markup.WriteString(html.EscapeString(s))", "w.markup.WriteString(html.EscapeString(html.EscapeString(s)))", "&amp;lt;"),
    ("publichttp/address.go", "TestAddressPolicy", '"192.0.2.0/24",', '"192.0.2.0/24", "8.8.8.8/32",', 'blocked "8.8.8.8"'),
    ("internal/requestid/requestid.go", "TestNestedRequests", "key{}, id)", 'key{}, id+"x")', "request ID escaped its scope"),
    ("internal/errtree/single.go", "TestSentinelIdentity", "return err == target", "return errors.Is(err, target)", "sentinel identity changed"),
    ("internal/errtree/single.go", "TestRollbackCause", "len(children) != 1", "len(children) < 1", "lost rollback cause"),
    ("internal/mailid/content.go", "TestContentIDLimit", "<= 980", "< 980", "length limit changed"),
    ("internal/mailid/content.go", "TestContentIDLimit", "<= 980", "<= 981", "length limit changed"),
    ("internal/testcases/leaks.go", "TestFailedShutdown", "after <= before", "after <= before+2", "leaked pipe accepted"),
    ("internal/testcases/leaks.go", "TestFailedShutdown", "return code", "return 0", "0 true"),
    ("internal/sim/schedule.go", "TestReplayAndShrink", "seed + i", "seed", "wrong seed sequence"),
    ("internal/naming/snake.go", "TestAcronymBoundaries", "([A-Z]+)", "([Z]+)", "http2_apiresponse"),
    ("model/issues.go", "TestValidationCauses", "return issues.All(), true", "return issues.All(), false", "lost validation"),
    ("mailbox/mime.go", "TestMIMEPublicLimits", "b.parts > b.maxParts", "b.parts > b.maxParts+1", "partial result"),
    ("mailbox/mime.go", "TestMIMEPublicLimits", "src.N == 0", "src.N < 0", "partial result"),
    ("mailbox/mime.go", "TestMIMEPublicLimits", "m.MaxParts > 128", "m.MaxParts > 129", "invalid configuration"),
    ("mailbox/mime.go", "TestMIMEPublicLimits", "return save(p)", "_ = save(p); return nil", "2 <nil>"),
    ("params/indexed.go", "TestIndexedCollections", "slices.Contains(spec.Fields, name)", "true", 'accepted "packs[7][name]"'),
    ("params/indexed.go", "TestIndexedCollections", 'rest == "" && slices.Contains', 'slices.Contains', 'accepted "packs[7][id][]"'),
    ("cache/memory/memory.go", "TestPrivateConnections", "db.SetMaxOpenConns(1)", "db.SetMaxOpenConns(2)", "memory store must use one connection"),
    ("record/core/diff.go", "TestTemporalDiff", "return identity.DateField(field)", "return identity.WallTimeField(field)", "clock changed a date"),
    ("record/core/diff.go", "TestTemporalDiff", "return identity.WallTimeField(field)", "return identity.DateField(field)", "lost wall time edit"),
    ("internal/sim/schedule.go", "TestReplayAndShrink", "err != nil || n == 0", "err != nil", "zero runs accepted"),
    ("internal/sim/schedule.go", "TestReplayAndShrink", 'ParseUint(value, 10, 64)', 'ParseUint(value, 16, 64)', "wrong seed sequence"),
    ("model/issues.go", "TestValidationCauses", "if !errtree.Single(err, nil)", "if false && !errtree.Single(err, nil)", "unexpected validation"),
    ("params/indexed.go", "TestIndexedCollections", "len(rows) >= spec.Limit", "len(rows) > spec.Limit", 'accepted "packs[1][id]"'),

    ("tools/crap/main.go", "TestReport", "newGap || len(s.violations)", "false && newGap || len(s.violations)", "err=<nil> output="),
    ("tools/crap/main.go", "TestReportWriteFailures", "s.load); err != nil", "s.load); err == io.EOF", 'write failure on "functions,"'),
    ("tools/crap/main.go", "TestRejectInvalidInputs", "if blk.numStmt != prev.numStmt", "if false && blk.numStmt != prev.numStmt", "accepted profile"),
    ("tools/testlog/reference.go", "TestReferenceCounts", "if req.required[use.testKey]", 'if req.required[use.testKey] && use.variable != "GRAIL_RAILS_ROOT"', "cross-engine test lacks GRAIL_RAILS_ROOT"),
    ("internal/view/compile.go", "TestPartialLiteralActionBoundary", '&& strings.HasPrefix(s, "{")', '&& (strings.HasPrefix(s, "{") || s == "safe")', "template action delimiter crosses a source boundary"),
    ("internal/view/view.go", "TestViewHandler", "return template.HTML(b.String())", "return template.HTML(template.HTMLEscapeString(b.String()))", "&amp;amp;"),
    ("internal/jobrun/lease.go", "TestHeartbeatStop", "if errors.Is(err, ErrClaimLost)", "if ctx.Err() == nil && errors.Is(err, ErrClaimLost)", "stop hid a lost claim"),
    ("signed/verifier.go", "TestVerifierDigestRotation", "matched != len(v.keys)-1, err", "matched != len(v.keys)-1 && false, err", "signed rotation: legacy=true, rotated=false"),
    ("signed/encryptor.go", "TestEncryption", "err == nil && rotated, err", "err == nil && rotated && false, err", "previous encryption key: rotated=false"),
    ("webpush/send.go", "TestDeliveryProtocols", "time.AfterFunc(time.Second, cancel)", "time.AfterFunc(time.Minute, cancel)", "accepted delivery stalled or retried"),
    ("internal/testcases/cases.go", "TestCaseBounds", "len(seen) != want", "len(seen) > want", "omit: <nil>"),
    ("internal/testcases/cases.go", "TestCaseBounds", "if seen[name]", "if false && seen[name]", "one:"),
    ("internal/naming/snake.go", "TestAcronymBoundaries", "[a-z0-9]", "[a-z]", "http2api_response"),
    ("web/server.go", "TestServePublicListener", "5 * time.Second", "6 * time.Second", "missing server deadlines"),
    ("web/server.go", "TestServePublicListener", "server.IdleTimeout = time.Minute", "server.IdleTimeout = time.Second", "missing server deadlines"),
    ("webpush/send.go", "TestDeliveryProtocols", "ForceAttemptHTTP2: true", "ForceAttemptHTTP2: false", "want HTTP/2"),
    ("webpush/send.go", "TestDeliveryProtocols", "ResponseHeaderTimeout: 10", "ResponseHeaderTimeout: 0", "delivery can wait indefinitely for headers"),
]


def test_package(path, test):
    # The public record schedule exercises the shared editor implementation.
    if test == "TestEditorSchedule":
        return Path("record")
    return path.parent.relative_to(ROOT)


def run(path, test, overlay=None):
    args = ["go", "test", "-count=1", "-json", "-run", f"^{test}$"]
    if overlay:
        args.append(f"-overlay={overlay}")
    package = test_package(path, test)
    result = subprocess.run([*args, f"./{package}"],
                            cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=180)
    events = [json.loads(line) for line in result.stdout.splitlines()]
    action = "fail" if overlay else "pass"
    output = "".join(e.get("Output", "") for e in events
                     if e.get("Test", "").split("/")[0] == test)
    if result.returncode != int(bool(overlay)) or not any(
        e.get("Test") == test and e["Action"] == action for e in events
    ):
        raise SystemExit(f"{test} expected {action}\n{result.stderr}\n{result.stdout}")
    return output


def check(directory):
    passed = set()
    required = set((ROOT / "tools/testlog/required.txt").read_text().splitlines())
    for name, test, before, after, message in CASES:
        path = ROOT / name
        target = f"github.com/mbriggs/grail/{test_package(path, test).as_posix()}.{test}"
        if target not in required:
            raise SystemExit(f"control needs a required standalone test: {target}")
        source = path.read_text()
        if source.count(before) != 1:
            raise SystemExit(f"stale replacement in {name}: {before}")
        if (name, test) not in passed:
            run(path, test)
            passed.add((name, test))
        mutant = directory / path.name
        mutant.write_text(source.replace(before, after))
        overlay = directory / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(path): str(mutant)}}))
        output = run(path, test, overlay)
        if message not in output:
            raise SystemExit(f"{test} missed {message!r}\n{output}")
        print(f"{test} caught {before!r} -> {after!r}", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        check(Path(temp))
