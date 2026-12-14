// ABOUTME: The hop's Bedrock client: SigV4-signed HTTP calls that carry a request body as it was sent,
// ABOUTME: for CountTokens, Converse, ConverseStream and the read of an inference profile.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// signingName is the SigV4 service name of both the Bedrock runtime and its control plane.
const signingName = "bedrock"

// maxReply bounds a reply the hop reads whole: a count, a profile, an error or a Converse reply.
const maxReply = 32 << 20

// bedrockClient calls Bedrock over plain HTTP requests rather than the SDK's typed operations, so a
// Converse request reaches the model with every field the caller wrote, including ones newer than this
// build. Calls are made once: a retry belongs to the caller, whose SDK already retries.
type bedrockClient struct {
	http             *http.Client
	creds            aws.CredentialsProvider
	signer           *v4.Signer
	region           string
	runtime, control string
}

func newBedrockClient(b Bedrock, creds aws.CredentialsProvider) *bedrockClient {
	return &bedrockClient{
		http:   &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()},
		creds:  creds,
		signer: v4.NewSigner(),
		region: b.Region, runtime: b.Endpoint, control: b.ControlEndpoint,
	}
}

// upstreamError is a call Bedrock answered with an error status.
type upstreamError struct {
	status  int
	message string
}

func (e *upstreamError) Error() string { return fmt.Sprintf("status %d: %s", e.status, e.message) }

// send signs and makes one request to base+escapedPath. sent reports whether the whole request was
// written before any error: a request that never left cannot have been billed.
func (c *bedrockClient) send(ctx context.Context, method, base, escapedPath string, body []byte) (*http.Response, bool, error) {
	// The transport reports the write from its own goroutine, which can outlive a failed Do.
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				sent.Store(true)
			}
		},
	})
	req, err := http.NewRequestWithContext(ctx, method, base+escapedPath, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	creds, err := c.creds.Retrieve(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("AWS credentials: %w", err)
	}
	hash := sha256.Sum256(body)
	if err := c.signer.SignHTTP(ctx, creds, req, hex.EncodeToString(hash[:]), signingName, c.region, time.Now()); err != nil {
		return nil, false, fmt.Errorf("signing: %w", err)
	}
	resp, err := c.http.Do(req)
	return resp, sent.Load(), err
}

// fetch makes one request and decodes its whole JSON reply into out. An error status is an upstreamError.
func (c *bedrockClient) fetch(ctx context.Context, method, base, escapedPath string, body []byte, out any) error {
	resp, _, err := c.send(ctx, method, base, escapedPath, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return &upstreamError{status: resp.StatusCode, message: errorMessage(raw)}
	}
	return json.Unmarshal(raw, out)
}

// countTokens asks Bedrock how many input tokens the Converse request input holds for the base model
// modelID. input is the request's own messages, system, toolConfig and additionalModelRequestFields.
func (c *bedrockClient) countTokens(ctx context.Context, modelID string, input map[string]json.RawMessage) (int64, error) {
	body, err := json.Marshal(map[string]any{"input": map[string]any{"converse": input}})
	if err != nil {
		return 0, err
	}
	var out struct {
		InputTokens *int64 `json:"inputTokens"`
	}
	if err := c.fetch(ctx, http.MethodPost, c.runtime, "/model/"+escapeLabel(modelID)+"/count-tokens", body, &out); err != nil {
		return 0, err
	}
	if out.InputTokens == nil || *out.InputTokens < 0 {
		return 0, fmt.Errorf("the reply carried no inputTokens")
	}
	return *out.InputTokens, nil
}

// profileModels is the model ARNs the inference profile id routes to (GetInferenceProfile).
func (c *bedrockClient) profileModels(ctx context.Context, id string) ([]string, error) {
	var out struct {
		Models []struct {
			ModelArn string `json:"modelArn"`
		} `json:"models"`
	}
	if err := c.fetch(ctx, http.MethodGet, c.control, "/inference-profiles/"+escapeLabel(id), nil, &out); err != nil {
		return nil, err
	}
	arns := make([]string, 0, len(out.Models))
	for _, m := range out.Models {
		arns = append(arns, m.ModelArn)
	}
	return arns, nil
}

// errorMessage is the message of a Bedrock error body, or the body itself when it has none.
func errorMessage(raw []byte) string {
	var body struct {
		Message  string `json:"message"`
		Message2 string `json:"Message"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if body.Message != "" {
			return body.Message
		}
		if body.Message2 != "" {
			return body.Message2
		}
	}
	return strings.TrimSpace(string(raw))
}

// escapeLabel percent-encodes a model id or ARN as one path segment, the way the AWS SDKs write it:
// everything but letters, digits, '-', '.', '_' and '~', so a ':' and an ARN's '/' are encoded.
func escapeLabel(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&15])
		}
	}
	return b.String()
}
