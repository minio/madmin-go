//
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
// along with this program. If not, see <http://www.gnu.org/licenses/>.
//

package madmin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Role is an IAM role: a set of policies for the sessions of the callers its
// trust policy admits.
type Role struct {
	Name string `json:"name"`
	// Policies holds the names of the role's policies.
	Policies []string `json:"policies,omitempty"`
	// TrustPolicy is the policy document that says who may assume the role.
	TrustPolicy json.RawMessage `json:"trustPolicy,omitempty"`
	// MaxSessionDuration is the longest a session of the role may last, in
	// seconds. 0 means unset.
	MaxSessionDuration int    `json:"maxSessionDuration,omitempty"`
	ConsoleEnabled     bool   `json:"consoleEnabled,omitempty"`
	Description        string `json:"description,omitempty"`
	// CreateDate and UpdateDate are reported by the server.
	CreateDate time.Time `json:"createDate,omitzero"`
	UpdateDate time.Time `json:"updateDate,omitzero"`
}

// RoleInfo is a role as the server reports it.
type RoleInfo struct {
	Role

	// ARN is arn:minio:iam:<region>::role/custom/<name>.
	ARN string `json:"arn,omitempty"`
}

// AddRole - creates a role, or replaces the role of the same name entirely: it
// is not a merge, so every field left zero is cleared on update.
func (adm *AdminClient) AddRole(ctx context.Context, role Role) error {
	content, err := json.Marshal(role)
	if err != nil {
		return err
	}

	queryValues := url.Values{}
	queryValues.Set("name", role.Name)

	reqData := requestData{
		relPath:     adminAPIPrefix + "/add-role",
		queryValues: queryValues,
		content:     content,
	}

	// Execute PUT on /minio/admin/v4/add-role to set role.
	resp, err := adm.executeMethod(ctx, http.MethodPut, reqData)

	defer closeResponse(resp)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return httpRespToErrorResponse(resp)
	}

	return nil
}

// InfoRole - get info on a role.
func (adm *AdminClient) InfoRole(ctx context.Context, name string) (RoleInfo, error) {
	queryValues := url.Values{}
	queryValues.Set("name", name)

	reqData := requestData{
		relPath:     adminAPIPrefix + "/info-role",
		queryValues: queryValues,
	}

	// Execute GET on /minio/admin/v4/info-role
	resp, err := adm.executeMethod(ctx, http.MethodGet, reqData)

	defer closeResponse(resp)
	if err != nil {
		return RoleInfo{}, err
	}

	if resp.StatusCode != http.StatusOK {
		return RoleInfo{}, httpRespToErrorResponse(resp)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return RoleInfo{}, err
	}

	var info RoleInfo
	err = json.Unmarshal(data, &info)
	return info, err
}

// ListRoles - list all roles.
func (adm *AdminClient) ListRoles(ctx context.Context) ([]RoleInfo, error) {
	reqData := requestData{
		relPath: adminAPIPrefix + "/list-roles",
	}

	// Execute GET on /minio/admin/v4/list-roles
	resp, err := adm.executeMethod(ctx, http.MethodGet, reqData)

	defer closeResponse(resp)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, httpRespToErrorResponse(resp)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var roles []RoleInfo
	if err = json.Unmarshal(data, &roles); err != nil {
		return nil, err
	}

	return roles, nil
}

// RemoveRole - remove a role.
func (adm *AdminClient) RemoveRole(ctx context.Context, name string) error {
	queryValues := url.Values{}
	queryValues.Set("name", name)

	reqData := requestData{
		relPath:     adminAPIPrefix + "/remove-role",
		queryValues: queryValues,
	}

	// Execute DELETE on /minio/admin/v4/remove-role to remove role.
	resp, err := adm.executeMethod(ctx, http.MethodDelete, reqData)

	defer closeResponse(resp)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return httpRespToErrorResponse(resp)
	}

	return nil
}
