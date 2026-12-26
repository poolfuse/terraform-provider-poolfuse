package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
}

func (c *Client) GetSSHKey(ctx context.Context, id string) (SSHKey, error) {
	keys, _, err := fetch[[]SSHKey](ctx, c, true, http.MethodGet, "/v1/ssh-keys", nil, nil, "")
	if err != nil {
		return SSHKey{}, err
	}
	for _, key := range keys {
		if key.ID == id {
			return key, nil
		}
	}
	return SSHKey{}, &APIError{Status: http.StatusNotFound, Code: "ssh_key_not_found", Detail: "SSH key is absent from the tenant key list", NotFound: true}
}

// CreateSSHKey registers a key. When the API rejects a duplicate with the
// tenant+fingerprint index, the row the API already holds is returned with
// adopted=true so the caller can tell the user whose name is authoritative.
func (c *Client) CreateSSHKey(ctx context.Context, name, publicKey string) (SSHKey, bool, error) {
	publicKey = strings.TrimSpace(publicKey)
	body := struct {
		Name      string `json:"name"`
		PublicKey string `json:"publicKey"`
	}{name, publicKey}
	row, err := replay(ctx, uuid.NewString(), func(key string) (SSHKey, error) {
		row, _, err := fetch[SSHKey](ctx, c, true, http.MethodPost, "/v1/ssh-keys", nil, body, key)
		if err == nil && (row.ID == "" || row.Name != name || row.PublicKey == "") {
			err = &APIError{Code: "invalid_response", Detail: "missing or unexpected SSH key in response", Ambiguous: true}
		}
		return row, err
	})
	if err != nil && sshKeyAlreadyExists(err) {
		// The tenant+fingerprint unique index rejected a duplicate: a retry after
		// a crash committed the key but lost the response, or another apply
		// registered it first. Adopt the row the API already holds so the
		// converge finishes instead of failing with nothing left to create.
		if existing, ok, lookupErr := c.findSSHKeyByMaterial(ctx, publicKey); lookupErr == nil && ok {
			return existing, true, nil
		}
	}
	return row, false, err
}

func sshKeyAlreadyExists(err error) bool {
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(api.Detail+" "+api.Code), "already exists")
}

func (c *Client) findSSHKeyByMaterial(ctx context.Context, publicKey string) (SSHKey, bool, error) {
	keys, _, err := fetch[[]SSHKey](ctx, c, true, http.MethodGet, "/v1/ssh-keys", nil, nil, "")
	if err != nil {
		return SSHKey{}, false, err
	}
	for _, key := range keys {
		if strings.TrimSpace(key.PublicKey) == publicKey {
			return key, true, nil
		}
	}
	return SSHKey{}, false, nil
}

type sshCleanup struct {
	ID        string `json:"id"`
	SSHKeyID  string `json:"sshKeyId"`
	CleanupID string `json:"cleanupId"`
	State     string `json:"state"`
}

func (c *Client) DeleteSSHKey(ctx context.Context, id string) error {
	path := "/v1/ssh-keys/" + url.PathEscape(id)
	key := c.WriteKey("delete-ssh-key", id)
	receipt, err := replay(ctx, key, func(key string) (sshCleanup, error) {
		data, _, err := fetch[sshCleanup](ctx, c, true, http.MethodDelete, path, nil, nil, key)
		return data, err
	})
	if IsNotFound(err) && !outcomeUnknown(err) {
		_, readErr := c.GetSSHKey(ctx, id)
		if IsNotFound(readErr) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if receipt.ID != id || receipt.CleanupID == "" {
		return errors.New("missing or unexpected SSH cleanup receipt")
	}
	switch receipt.State {
	case "terminal_succeeded":
		return nil
	case "terminal_blocked":
		return fmt.Errorf("SSH cleanup %s is blocked", receipt.CleanupID)
	}
	return c.poll(ctx, "SSH key cleanup "+receipt.CleanupID, func() (bool, error) {
		data, _, err := fetch[sshCleanup](ctx, c, true, http.MethodGet,
			"/v1/ssh-key-cleanups/"+url.PathEscape(receipt.CleanupID), nil, nil, "")
		if err != nil {
			return false, err
		}
		if data.ID != receipt.CleanupID || data.SSHKeyID != id {
			return false, errors.New("unexpected SSH cleanup result")
		}
		switch data.State {
		case "terminal_succeeded":
			return true, nil
		case "terminal_blocked":
			return false, fmt.Errorf("SSH cleanup %s is blocked", receipt.CleanupID)
		default:
			return false, nil
		}
	})
}
