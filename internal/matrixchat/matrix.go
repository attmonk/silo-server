package matrixchat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type MatrixClient struct{ http *http.Client }

func NewMatrixClient(client *http.Client) *MatrixClient {
	return &MatrixClient{http: boundedHTTPClient(client)}
}

func (c *MatrixClient) VerifyIdentity(ctx context.Context, config Config, server, token string) (string, error) {
	if server != config.ServerName || token == "" || len(token) > 8192 {
		return "", ErrInvalidProof
	}
	target := strings.TrimRight(config.HomeserverURL, "/") + "/_matrix/federation/v1/openid/userinfo?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", ErrUnavailable
	}
	response, err := c.http.Do(req)
	if err != nil {
		return "", ErrUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return "", ErrInvalidProof
	}
	if response.StatusCode != http.StatusOK {
		return "", ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil || len(data) > 8192 {
		return "", ErrUnavailable
	}
	var identity struct {
		Subject string `json:"sub"`
	}
	if json.Unmarshal(data, &identity) != nil || !validUserID(identity.Subject, server) || identity.Subject == config.BotUserID {
		return "", ErrInvalidProof
	}
	return identity.Subject, nil
}
