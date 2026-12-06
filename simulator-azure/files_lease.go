package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

const (
	filesLeaseAvailable = "available"
	filesLeaseLeased    = "leased"
	filesLeaseBreaking  = "breaking"
	filesLeaseBroken    = "broken"
	filesLeaseExpired   = "expired"
)

// filesSnapshotLeasePath keys a share snapshot's lease beside the share's. A
// file name cannot contain '?', so the key never meets a file's.
func filesSnapshotLeasePath(snapshot string) string { return "?sharesnapshot=" + snapshot }

// filesLeaseWords names a leased resource the way the Files error codes and
// messages do: "FileShare" and "file share" for a share or share snapshot,
// "File" and "file" for a file.
func filesLeaseWords(resource string) (code, noun string) {
	if resource == "file" {
		return "File", "file"
	}
	return "FileShare", "file share"
}

func filesLeaseStateAt(lease FileLeaseData, recorded bool, now int64) string {
	switch {
	case !recorded:
		return filesLeaseAvailable
	case lease.Broken, lease.BreakAt != 0 && now >= lease.BreakAt:
		return filesLeaseBroken
	case lease.BreakAt != 0:
		return filesLeaseBreaking
	case lease.ExpiresAt != 0 && now >= lease.ExpiresAt:
		return filesLeaseExpired
	default:
		return filesLeaseLeased
	}
}

// filesLease reads the lease recorded on a share, share snapshot or file and
// the state its clock puts it in now.
func filesLease(account, share, entryPath string) (FileLeaseData, string) {
	lease, ok := fileLeases.Get(fileLeaseKey(account, share, entryPath))
	return lease, filesLeaseStateAt(lease, ok, time.Now().Unix())
}

func filesLeaseLocks(state string) bool {
	return state == filesLeaseLeased || state == filesLeaseBreaking
}

// filesLeaseDurationWord is the lease duration a locked resource reports.
func filesLeaseDurationWord(lease FileLeaseData) string {
	if lease.Duration > 0 {
		return "fixed"
	}
	return "infinite"
}

// writeFilesLeaseHeaders reports a resource's lease as Get Share Properties and
// Get File Properties do.
func writeFilesLeaseHeaders(w http.ResponseWriter, account, share, entryPath string) {
	lease, state := filesLease(account, share, entryPath)
	w.Header().Set("x-ms-lease-state", state)
	if !filesLeaseLocks(state) {
		w.Header().Set("x-ms-lease-status", "unlocked")
		return
	}
	w.Header().Set("x-ms-lease-status", "locked")
	w.Header().Set("x-ms-lease-duration", filesLeaseDurationWord(lease))
}

// filesLeaseRefusal decides whether a request carrying the lease ID supplied
// (empty when it carries none) may act on a resource, following the Lease Share
// and Lease File outcome tables: a write to a locked resource needs the lease's
// ID, and any request that names a lease ID needs that lease to be active.
func filesLeaseRefusal(account, share, entryPath, resource, supplied string, write bool) error {
	lease, state := filesLease(account, share, entryPath)
	code, noun := filesLeaseWords(resource)
	if supplied == "" {
		if write && filesLeaseLocks(state) {
			return &filesRefusal{"LeaseIdMissingWith" + code + "Operation",
				"There is currently a lease on the " + noun + " and no lease ID was specified in the request.",
				http.StatusPreconditionFailed}
		}
		return nil
	}
	switch state {
	case filesLeaseAvailable:
		return &filesRefusal{"LeaseNotPresentWith" + code + "Operation",
			"There is currently no lease on the " + noun + ".", http.StatusPreconditionFailed}
	case filesLeaseBroken, filesLeaseExpired:
		return &filesRefusal{"LeaseLostWith" + code + "Operation",
			"A lease ID was specified, but the lease for the " + noun + " has expired.", http.StatusPreconditionFailed}
	}
	if !strings.EqualFold(supplied, lease.LeaseID) {
		return &filesRefusal{"LeaseIdMismatchWith" + code + "Operation",
			"The lease ID specified did not match the lease ID for the " + noun + ".", http.StatusPreconditionFailed}
	}
	return nil
}

// filesRequireLease enforces a lease on a write.
func filesRequireLease(w http.ResponseWriter, r *http.Request, account, share, entryPath, resource string) bool {
	if err := filesLeaseRefusal(account, share, entryPath, resource, r.Header.Get("x-ms-lease-id"), true); err != nil {
		writeFilesRefusal(w, err)
		return false
	}
	return true
}

// filesReadAdmitted enforces a lease ID a read names; a read without one goes
// through whatever the lease.
func filesReadAdmitted(w http.ResponseWriter, r *http.Request, account, share, entryPath, resource string) bool {
	if err := filesLeaseRefusal(account, share, entryPath, resource, r.Header.Get("x-ms-lease-id"), false); err != nil {
		writeFilesRefusal(w, err)
		return false
	}
	return true
}

type filesLeaseRequest struct {
	action         string
	leaseID        string
	proposedID     string
	duration       int
	hasDuration    bool
	breakPeriod    int
	hasBreakPeriod bool
}

// applyFilesLeaseAction runs one lease action on a share, share snapshot or
// file as the Lease Share and Lease File outcome tables lay out. It returns the
// lease ID the response reports, the seconds until a break completes, and the
// success status.
func applyFilesLeaseAction(account, share, entryPath, resource string, req filesLeaseRequest) (leaseID string, breakSeconds int, status int, err error) {
	key := fileLeaseKey(account, share, entryPath)
	lease, state := filesLease(account, share, entryPath)
	now := time.Now()
	code, noun := filesLeaseWords(resource)
	matches := lease.LeaseID != "" && strings.EqualFold(req.leaseID, lease.LeaseID)
	notPresent := &filesRefusal{"LeaseNotPresentWith" + code + "LeaseOperation",
		"There is currently no lease on the " + noun + ".", http.StatusConflict}
	mismatch := &filesRefusal{"LeaseIdMismatchWith" + code + "LeaseOperation",
		"The lease ID specified did not match the lease ID for the " + noun + ".", http.StatusConflict}

	switch req.action {
	case "acquire":
		if !req.hasDuration {
			return "", 0, 0, &filesRefusal{"MissingRequiredHeader",
				"An HTTP header that's mandatory for this request is not specified: x-ms-lease-duration.", http.StatusBadRequest}
		}
		switch state {
		case filesLeaseLeased:
			if req.proposedID == "" || !strings.EqualFold(req.proposedID, lease.LeaseID) {
				return "", 0, 0, &filesRefusal{"LeaseAlreadyPresent", "There is already a lease present.", http.StatusConflict}
			}
		case filesLeaseBreaking:
			return "", 0, 0, &filesRefusal{"LeaseIsBreakingAndCannotBeAcquired",
				"There is currently a pending break operation and the lease cannot be acquired until it is broken.", http.StatusConflict}
		}
		id := req.proposedID
		if id == "" {
			id = sim.NewUUID()
		}
		next := FileLeaseData{Account: account, Share: share, Path: entryPath, LeaseID: id, Duration: req.duration}
		if req.duration > 0 {
			next.ExpiresAt = now.Add(time.Duration(req.duration) * time.Second).Unix()
		}
		fileLeases.Put(key, next)
		return id, 0, http.StatusCreated, nil

	case "renew":
		if resource == "file" {
			break
		}
		switch {
		case state == filesLeaseAvailable:
			return "", 0, 0, notPresent
		case !matches:
			return "", 0, 0, mismatch
		case state == filesLeaseBreaking || state == filesLeaseBroken:
			return "", 0, 0, &filesRefusal{"LeaseIsBrokenAndCannotBeRenewed",
				"The lease ID matched, but the lease has been broken explicitly and cannot be renewed.", http.StatusConflict}
		}
		if lease.Duration > 0 {
			lease.ExpiresAt = now.Add(time.Duration(lease.Duration) * time.Second).Unix()
		}
		fileLeases.Put(key, lease)
		return lease.LeaseID, 0, http.StatusOK, nil

	case "change":
		if req.proposedID == "" {
			return "", 0, 0, &filesRefusal{"MissingRequiredHeader",
				"An HTTP header that's mandatory for this request is not specified: x-ms-proposed-lease-id.", http.StatusBadRequest}
		}
		switch state {
		case filesLeaseAvailable:
			return "", 0, 0, notPresent
		case filesLeaseLeased:
			if !matches && !strings.EqualFold(req.proposedID, lease.LeaseID) {
				return "", 0, 0, mismatch
			}
			lease.LeaseID = req.proposedID
			fileLeases.Put(key, lease)
			return lease.LeaseID, 0, http.StatusOK, nil
		case filesLeaseBreaking:
			if !matches {
				return "", 0, 0, mismatch
			}
			return "", 0, 0, &filesRefusal{"LeaseIsBreakingAndCannotBeChanged",
				"The lease ID matched, but the lease is currently in breaking state and cannot be changed.", http.StatusConflict}
		default:
			if !matches {
				return "", 0, 0, mismatch
			}
			return "", 0, 0, notPresent
		}

	case "release":
		if state == filesLeaseAvailable {
			return "", 0, 0, notPresent
		}
		if !matches {
			return "", 0, 0, mismatch
		}
		fileLeases.Delete(key)
		return "", 0, http.StatusOK, nil

	case "break":
		switch state {
		case filesLeaseAvailable:
			return "", 0, 0, notPresent
		case filesLeaseBroken, filesLeaseExpired:
			lease.Broken, lease.BreakAt = true, 0
			fileLeases.Put(key, lease)
			return "", 0, http.StatusAccepted, nil
		}
		remaining := 0
		if resource != "file" {
			left := -1
			if state == filesLeaseBreaking {
				left = secondsUntil(lease.BreakAt, now)
			} else if lease.Duration > 0 {
				left = secondsUntil(lease.ExpiresAt, now)
			}
			switch {
			case req.hasBreakPeriod && (left < 0 || req.breakPeriod < left):
				remaining = req.breakPeriod
			case left > 0:
				remaining = left
			}
		}
		if remaining == 0 {
			lease.Broken, lease.BreakAt = true, 0
		} else {
			lease.BreakAt = now.Add(time.Duration(remaining) * time.Second).Unix()
		}
		fileLeases.Put(key, lease)
		return "", remaining, http.StatusAccepted, nil
	}
	return "", 0, 0, &filesRefusal{"InvalidHeaderValue",
		"The value for one of the HTTP headers is not in the correct format: x-ms-lease-action.", http.StatusBadRequest}
}

// secondsUntil rounds the time left before the Unix second at up to whole
// seconds, never below zero.
func secondsUntil(at int64, now time.Time) int {
	left := time.Unix(at, 0).Sub(now)
	if left <= 0 {
		return 0
	}
	return int((left + time.Second - 1) / time.Second)
}

// filesHandleLease is Lease Share and Lease File on the data plane. A file
// lease never expires and breaks at once, so Lease File takes only -1 as its
// duration and no break period.
func filesHandleLease(w http.ResponseWriter, r *http.Request, account, share, entryPath, resource string, etag, lastModified string) {
	req := filesLeaseRequest{
		action:     strings.ToLower(strings.TrimSpace(r.Header.Get("x-ms-lease-action"))),
		leaseID:    r.Header.Get("x-ms-lease-id"),
		proposedID: r.Header.Get("x-ms-proposed-lease-id"),
	}
	if req.action == "" {
		writeStorageError(w, "MissingRequiredHeader",
			"An HTTP header that's mandatory for this request is not specified: x-ms-lease-action.",
			http.StatusBadRequest)
		return
	}
	if raw := r.Header.Get("x-ms-lease-duration"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || (n != -1 && (resource == "file" || n < 15 || n > 60)) {
			writeStorageError(w, "InvalidHeaderValue",
				"The value for one of the HTTP headers is not in the correct format: x-ms-lease-duration.",
				http.StatusBadRequest)
			return
		}
		req.duration, req.hasDuration = n, true
	}
	if raw := r.Header.Get("x-ms-lease-break-period"); raw != "" && resource != "file" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 60 {
			writeStorageError(w, "InvalidHeaderValue",
				"The value for one of the HTTP headers is not in the correct format: x-ms-lease-break-period.",
				http.StatusBadRequest)
			return
		}
		req.breakPeriod, req.hasBreakPeriod = n, true
	}
	id, seconds, status, err := applyFilesLeaseAction(account, share, entryPath, resource, req)
	if err != nil {
		writeFilesRefusal(w, err)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", lastModified)
	if id != "" {
		w.Header().Set("x-ms-lease-id", id)
	}
	if req.action == "break" {
		w.Header().Set("x-ms-lease-time", strconv.Itoa(seconds))
	}
	w.WriteHeader(status)
}

// filesDropLeases removes every lease recorded under a share, which is what
// destroying the share does to the locks held on it, its snapshots and its
// files.
func filesDropLeases(account, share string) {
	for _, lease := range fileLeasesUnder(filesSharePrefix(account, share)) {
		fileLeases.Delete(fileLeaseKey(lease.Account, lease.Share, lease.Path))
	}
}

// filesShareDeletable decides whether Delete Share may take share with its
// snapshots, given the lease ID the request carries and its
// x-ms-delete-snapshots option ("", "include" or "include-leased").
func filesShareDeletable(account, share, leaseID, deleteSnapshots string) error {
	if err := filesLeaseRefusal(account, share, "", "share", leaseID, true); err != nil {
		return err
	}
	snapshots := fileShareSnapshotsUnder(filesSharePrefix(account, share))
	if len(snapshots) == 0 {
		return nil
	}
	switch deleteSnapshots {
	case "":
		return &filesRefusal{"ShareHasSnapshots",
			"The share has snapshots and the operation requires no snapshots.", http.StatusConflict}
	case "include":
		for _, snap := range snapshots {
			if _, state := filesLease(account, share, filesSnapshotLeasePath(snap.Snapshot)); filesLeaseLocks(state) {
				return &filesRefusal{"DeleteShareWhenSnapshotLeased",
					"Unable to delete share because one or more share snapshots have active leases.", http.StatusConflict}
			}
		}
	}
	return nil
}

// filesFileReadAdmitted admits a read of a file in the share itself; a read of
// a snapshot's copy reads what no lease guards.
func filesFileReadAdmitted(w http.ResponseWriter, r *http.Request, account, share, filePath string) bool {
	if r.URL.Query().Get("sharesnapshot") != "" {
		return true
	}
	return filesReadAdmitted(w, r, account, share, filePath, "file")
}
