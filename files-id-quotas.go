// Copyright (c) 2015-2026 MinIO, Inc.
//
// This file is part of MinIO Object Storage stack
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as
// published by the Free Software Foundation, either version 3 of the
// License, or (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.

package madmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// FilesQuotaScope names whom a per-id quota limits: the owner of a file, its
// group or its project.
type FilesQuotaScope string

const (
	FilesQuotaUser    FilesQuotaScope = "user"
	FilesQuotaGroup   FilesQuotaScope = "group"
	FilesQuotaProject FilesQuotaScope = "project"
)

// Valid reports whether s is one of the three scopes.
func (s FilesQuotaScope) Valid() bool {
	return s == FilesQuotaUser || s == FilesQuotaGroup || s == FilesQuotaProject
}

// FilesIDQuota is the quota of one user, group or project on an export. Bytes
// are the sum of the sizes of the files the id owns; inodes are its files,
// directories and links. A limit of 0 is unlimited. A hard limit refuses a
// change at once. A soft limit refuses only once usage has stayed over it for
// the export's grace period, as Linux disk quotas do.
type FilesIDQuota struct {
	Scope FilesQuotaScope `json:"scope"`
	ID    uint32          `json:"id"`

	HardBytes  uint64 `json:"hardBytes"`
	SoftBytes  uint64 `json:"softBytes"`
	HardInodes uint64 `json:"hardInodes"`
	SoftInodes uint64 `json:"softInodes"`

	// UsedBytes and UsedInodes are what the id uses, as the export's cells
	// last reported it: up to a few seconds old.
	UsedBytes  uint64 `json:"usedBytes"`
	UsedInodes uint64 `json:"usedInodes"`

	// GraceBytesEnds is when the grace of the byte soft limit ends, nil while
	// usage is under it. Past it, the soft limit refuses as a hard one does.
	GraceBytesEnds *time.Time `json:"graceBytesEnds,omitempty"`
	// GraceInodesEnds is the same for inodes.
	GraceInodesEnds *time.Time `json:"graceInodesEnds,omitempty"`
}

// FilesIDQuotas is every user, group and project quota of an export, and how
// long an id may stay over a soft limit.
type FilesIDQuotas struct {
	Name     string `json:"name"`
	ExportID uint64 `json:"exportID"`

	// GraceBytesSecs and GraceInodesSecs are the grace periods, in seconds.
	GraceBytesSecs  uint64 `json:"graceBytesSecs"`
	GraceInodesSecs uint64 `json:"graceInodesSecs"`

	Quotas []FilesIDQuota `json:"quotas"`
}

// MarshalJSON encodes a nil Quotas as [], so a reply always lists its quotas.
func (q FilesIDQuotas) MarshalJSON() ([]byte, error) {
	type plain FilesIDQuotas
	if q.Quotas == nil {
		q.Quotas = []FilesIDQuota{}
	}
	return json.Marshal(plain(q))
}

// FilesIDQuotaChange is a change to one id's limits. Each field that is set
// sets that limit, 0 meaning unlimited, and a nil one keeps its value. Setting
// every limit to 0 removes the id's quota.
type FilesIDQuotaChange struct {
	HardBytes  *uint64 `json:"hardBytes,omitempty"`
	SoftBytes  *uint64 `json:"softBytes,omitempty"`
	HardInodes *uint64 `json:"hardInodes,omitempty"`
	SoftInodes *uint64 `json:"softInodes,omitempty"`
}

// FilesQuotaGraceChange is a change to an export's grace periods, in seconds.
// A nil field keeps its value.
type FilesQuotaGraceChange struct {
	BytesSecs  *uint64 `json:"bytesSecs,omitempty"`
	InodesSecs *uint64 `json:"inodesSecs,omitempty"`
}

// FilesExportIDQuotas returns every user, group and project quota of an
// export. export is a name or a numeric export id, sent as given.
//
// AIStor answers FilesErrNotImplemented when AIStor Files on the export's node predates
// per-id quotas, or when the cluster's Files format level is below 9, for
// which AIStor Files itself answers unavailable. The reply is AIStor's: it
// names the export and uses these keys, not AIStor Files' own document.
func (adm *AdminClient) FilesExportIDQuotas(ctx context.Context, export string) (FilesIDQuotas, error) {
	relPath, err := filesExportPath(export, "/quotas")
	if err != nil {
		return FilesIDQuotas{}, err
	}
	var resp FilesIDQuotas
	err = adm.filesJSON(ctx, requestData{relPath: relPath}, &resp)
	return resp, err
}

// SetFilesExportIDQuota sets the limits of one user, group or project of an
// export, and returns the export's quotas with the change in place. export is
// a name or a numeric export id, sent as given.
//
// The export applies the change within a second or so across all its cells,
// and keeps it on AIStor, so it outlives restarts and cell moves. The change
// sets absolute limits, so a request whose outcome is unknown is repeated.
//
// A change that sets no limit is refused locally.
func (adm *AdminClient) SetFilesExportIDQuota(ctx context.Context, export string, scope FilesQuotaScope, id uint32, change FilesIDQuotaChange) (FilesIDQuotas, error) {
	if !scope.Valid() {
		return FilesIDQuotas{}, fmt.Errorf("invalid quota scope %q: want user, group or project", scope)
	}
	if change == (FilesIDQuotaChange{}) {
		return FilesIDQuotas{}, errors.New("the change sets no limit")
	}
	relPath, err := filesExportPath(export, "/quotas/"+string(scope)+"/"+strconv.FormatUint(uint64(id), 10))
	if err != nil {
		return FilesIDQuotas{}, err
	}
	var resp FilesIDQuotas
	err = adm.filesWrite(ctx, filesWriteRequest{
		method: http.MethodPut, reqData: requestData{relPath: relPath},
		in: change, out: &resp, repeatUnknown: true,
	})
	return resp, err
}

// SetFilesExportQuotaGrace sets how long an id may stay over a soft limit on
// an export, and returns the export's quotas. A grace already running keeps
// the deadline it started with. Until one is set, it is 7 days.
//
// A change that sets neither period is refused locally.
func (adm *AdminClient) SetFilesExportQuotaGrace(ctx context.Context, export string, change FilesQuotaGraceChange) (FilesIDQuotas, error) {
	if change == (FilesQuotaGraceChange{}) {
		return FilesIDQuotas{}, errors.New("the change sets no grace period")
	}
	relPath, err := filesExportPath(export, "/quotas/grace")
	if err != nil {
		return FilesIDQuotas{}, err
	}
	var resp FilesIDQuotas
	err = adm.filesWrite(ctx, filesWriteRequest{
		method: http.MethodPut, reqData: requestData{relPath: relPath},
		in: change, out: &resp, repeatUnknown: true,
	})
	return resp, err
}

// FilesProjectState is how far putting a directory in a project has come.
type FilesProjectState string

const (
	// FilesProjectRunning is a walk over the directory still running.
	FilesProjectRunning FilesProjectState = "running"
	// FilesProjectDone is a directory whose every entry is in the project.
	FilesProjectDone FilesProjectState = "done"
	// FilesProjectFailed is a walk that stopped; the entries it set stay set,
	// and setting the project again finishes the rest.
	FilesProjectFailed FilesProjectState = "failed"
)

// FilesProject is one directory of an export put in a project. A project
// quota counts every file in the project, whoever owns it. As on XFS and ext4
// (chattr -p N +P), the directory passes its project to every new entry under
// it, and a rename into it of a file of another project fails with EXDEV. NFS
// has no attribute for a project, so a client can neither see nor set one.
type FilesProject struct {
	// Path is the directory, absolute within the export, as it was named when
	// it was put in the project.
	Path    string            `json:"path"`
	Project uint32            `json:"project"`
	State   FilesProjectState `json:"state"`

	// Inodes is how many entries the walk has set so far, as the node that
	// runs it reports; 0 once another node, or an earlier run, finished it.
	Inodes uint64 `json:"inodes"`

	// Error is why a FilesProjectFailed walk stopped.
	Error string `json:"error,omitempty"`
}

// FilesProjects is every directory of an export put in a project.
type FilesProjects struct {
	Name     string         `json:"name"`
	ExportID uint64         `json:"exportID"`
	Projects []FilesProject `json:"projects"`
}

// MarshalJSON encodes a nil Projects as [].
func (p FilesProjects) MarshalJSON() ([]byte, error) {
	type plain FilesProjects
	if p.Projects == nil {
		p.Projects = []FilesProject{}
	}
	return json.Marshal(plain(p))
}

// filesProjectBody is the body of SetFilesExportProject. Project carries no
// omitempty: 0 takes the directory out of any project.
type filesProjectBody struct {
	Path    string `json:"path"`
	Project uint32 `json:"project"`
}

// FilesExportProjects returns the directories of an export put in a project.
// export is a name or a numeric export id, sent as given.
func (adm *AdminClient) FilesExportProjects(ctx context.Context, export string) (FilesProjects, error) {
	relPath, err := filesExportPath(export, "/projects")
	if err != nil {
		return FilesProjects{}, err
	}
	var resp FilesProjects
	err = adm.filesJSON(ctx, requestData{relPath: relPath}, &resp)
	return resp, err
}

// SetFilesExportProject puts the directory at path, absolute within the
// export, and everything under it in project, as xfs_quota project -s does:
// every entry already under it moves to the project with its usage, and every
// new one takes it. Project 0 takes the directory out of any project. No entry
// is refused for a quota, so a project can end up over its limit.
//
// The export walks the directory on its own and the call returns at once;
// FilesExportProjects shows how far the walk got. Setting the same project
// again is harmless, so a request whose outcome is unknown is repeated. A walk
// already running on the same path refuses another with FilesErrNodeBusy, which
// a repeat meets when the unknown attempt did start the walk.
//
// A path that is not absolute, or names "." or "..", is refused locally.
func (adm *AdminClient) SetFilesExportProject(ctx context.Context, export, path string, project uint32) (FilesProjects, error) {
	if !strings.HasPrefix(path, "/") {
		return FilesProjects{}, fmt.Errorf("invalid path %q: want one absolute within the export, such as /teamA", path)
	}
	for _, name := range strings.Split(path, "/") {
		if name == "." || name == ".." {
			return FilesProjects{}, fmt.Errorf("invalid path %q: \".\" and \"..\" are not allowed in it", path)
		}
	}
	relPath, err := filesExportPath(export, "/projects")
	if err != nil {
		return FilesProjects{}, err
	}
	var resp FilesProjects
	err = adm.filesWrite(ctx, filesWriteRequest{
		method: http.MethodPut, reqData: requestData{relPath: relPath},
		in: filesProjectBody{Path: path, Project: project}, out: &resp, repeatUnknown: true,
	})
	return resp, err
}
