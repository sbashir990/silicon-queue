package queue

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const serviceAccount = "/var/run/secrets/kubernetes.io/serviceaccount/"

type Client struct {
	http      *http.Client
	jobsURL   string
	tokenPath string
}

func InClusterClient() (*Client, error) {
	namespace, err := os.ReadFile(serviceAccount + "namespace")
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(serviceAccount + "ca.crt")
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("invalid Kubernetes CA")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &Client{
		http: &http.Client{
			Transport: transport, Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		jobsURL:   "https://kubernetes.default.svc/apis/batch/v1/namespaces/" + url.PathEscape(strings.TrimSpace(string(namespace))) + "/jobs",
		tokenPath: serviceAccount + "token",
	}, nil
}

func (c *Client) request(ctx context.Context, method, target string, body []byte, result any) error {
	token, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
		return fmt.Errorf("%s Kubernetes Jobs returned %s: %s", method, response.Status, data)
	}
	if result != nil {
		return json.NewDecoder(response.Body).Decode(result)
	}
	_, err = io.Copy(io.Discard, response.Body)
	return err
}

func (c *Client) List(ctx context.Context) ([]Job, error) {
	query := url.Values{"labelSelector": {Selector}, "limit": {"250"}}
	var jobs []Job
	for {
		var page struct {
			Metadata struct{ Continue string }
			Items    []Job
		}
		if err := c.request(ctx, http.MethodGet, c.jobsURL+"?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		jobs = append(jobs, page.Items...)
		if page.Metadata.Continue == "" {
			return jobs, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
}

func (c *Client) Dispatch(ctx context.Context, decision Decision) error {
	if decision.Name == "" || decision.Version == "" || decision.Reason != "dispatch" {
		return fmt.Errorf("invalid dispatch decision")
	}
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"resourceVersion": decision.Version},
		"spec":     map[string]bool{"suspend": false},
	})
	if err != nil {
		return err
	}
	return c.request(ctx, http.MethodPatch, c.jobsURL+"/"+url.PathEscape(decision.Name), patch, nil)
}
