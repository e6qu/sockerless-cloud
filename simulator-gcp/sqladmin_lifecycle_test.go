package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A restart settles the operations it caught unfinished, and an instance
// takes one operation at a time.
func TestSQLRecoverOperationsSettlesInterruptedOperations(t *testing.T) {
	srv := buildOperationsTestSimulator(t)
	orphan := newSQLOperationRunning("p", "RESTART", "orders")
	sqlRecoverOperations()
	op, _ := sqlOperations.Get(sqlOperationKey("p", orphan.Name))
	if op.Status != "DONE" || op.Error == nil || op.EndTime == "" {
		t.Fatalf("recovered operation %+v", op)
	}

	do := func(path, body string) int {
		req := httptest.NewRequest(http.MethodPost, "http://sqladmin.googleapis.com"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := do("/v1/projects/p/instances", `{"name":"orders","databaseVersion":"SQLSERVER_2022_STANDARD"}`); code != http.StatusOK {
		t.Fatalf("insert: %d", code)
	}
	blocker := newSQLOperationRunning("p", "BACKUP_VOLUME", "orders")
	if code := do("/v1/projects/p/instances/orders/restart", ""); code != http.StatusConflict {
		t.Fatalf("a restart while %s runs answered %d, want 409", blocker.OperationType, code)
	}
	sqlSettleOperation("p", blocker.Name, nil)
	if code := do("/v1/projects/p/instances/orders/restart", ""); code != http.StatusOK {
		t.Fatalf("a restart once the instance is idle answered %d", code)
	}
}

// The audit record of a Cloud SQL call waits on the key the operation's end
// announces, so its closing entry follows the operation's end.
func TestSQLOperationEndWakesItsAuditRecord(t *testing.T) {
	buildOperationsTestSimulator(t)
	op := newSQLOperationRunning("audit-sql-p", "RESTART", "orders")
	audited := auditCloudSQLOperation("audit-sql-p", op.Name, op.Status)
	if _, _, done := audited.settled(); done || audited.done {
		t.Fatal("the audit record reads a running operation as done")
	}
	woken := gcpOperationDone.Changed(audited.wake)
	sqlSettleOperation("audit-sql-p", op.Name, nil)
	select {
	case <-woken:
	default:
		t.Fatalf("the operation's end did not wake %q, the key its audit record waits on", audited.wake)
	}
	if _, status, done := audited.settled(); !done || len(status) != 0 {
		t.Fatalf("settled = %v %v, want done with an OK status", status, done)
	}
}
