package federation

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"trip2g/internal/model"
	"trip2g/internal/ssrfsafe"

	"github.com/mailru/easyjson"
	"github.com/valyala/fasthttp"
)

const (
	defaultTimeout = 2 * time.Second
	userAgent      = "trip2g-federation/1.0"
)

type Client struct {
	peer    model.FederationPeer
	http    *fasthttp.Client
	timeout time.Duration
}

// NewClient builds a client for one peer. timeout bounds each request to it;
// zero means defaultTimeout.
func NewClient(peer model.FederationPeer, http *fasthttp.Client, devMode bool, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if http == nil {
		http = &fasthttp.Client{
			MaxResponseBodySize: model.FederationMaxResponseBody,
		}
		if !devMode {
			http.DialTimeout = ssrfsafe.DialTimeout
		}
	}
	return &Client{
		peer:    peer,
		http:    http,
		timeout: timeout,
	}
}

func (c *Client) ListNotes(ctx context.Context, params model.MCPListNotesParams) (model.FederationResult, error) {
	return c.callTool(ctx, "list_notes", params)
}

func (c *Client) FederatedListNotes(ctx context.Context, params model.MCPListNotesParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_list_notes", params)
}

func (c *Client) Search(ctx context.Context, params model.MCPSearchParams) (model.FederationResult, error) {
	return c.callTool(ctx, "search", params)
}

func (c *Client) Similar(ctx context.Context, params model.MCPSimilarParams) (model.FederationResult, error) {
	return c.callTool(ctx, "similar", params)
}

func (c *Client) NoteHTML(ctx context.Context, params model.MCPNoteHTMLParams) (model.FederationResult, error) {
	return c.callTool(ctx, "note_html", params)
}

func (c *Client) FederatedSearch(ctx context.Context, params model.MCPSearchParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_search", params)
}

func (c *Client) FederatedSimilar(ctx context.Context, params model.MCPSimilarParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_similar", params)
}

func (c *Client) FederatedNoteHTML(ctx context.Context, params model.MCPNoteHTMLParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_note_html", params)
}

func (c *Client) Expand(ctx context.Context, params model.MCPExpandParams) (model.FederationResult, error) {
	return c.callTool(ctx, "expand", params)
}

func (c *Client) FederatedExpand(ctx context.Context, params model.MCPExpandParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_expand", params)
}

func (c *Client) GraphQLRequest(ctx context.Context, params model.MCPGraphQLParams) (model.FederationResult, error) {
	return c.callTool(ctx, "graphql_request", params)
}

func (c *Client) Instructions(ctx context.Context) (model.FederationResult, error) {
	return c.callTool(ctx, "instructions", nil)
}

func (c *Client) FederatedInstructions(ctx context.Context, params model.MCPInstructionsParams) (model.FederationResult, error) {
	return c.callTool(ctx, "federated_instructions", params)
}

func (c *Client) callTool(ctx context.Context, name string, args any) (model.FederationResult, error) {
	if c == nil {
		return model.FederationResult{}, errors.New("federation client is nil")
	}
	if c.peer.KBURL == "" {
		return model.FederationResult{}, errors.New("federation peer url is empty")
	}

	rid := strconv.FormatInt(time.Now().UnixNano(), 10)
	body, err := easyjson.Marshal(rpcRequest{
		JSONRPC: "2.0",
		Method:  "tools/call",
		Params: toolParams{
			Name:      name,
			Arguments: args,
		},
		ID: rid,
	})
	if err != nil {
		return model.FederationResult{}, fmt.Errorf("marshal federation request: %w", err)
	}

	resp, err := c.send(ctx, body, rid, c.peer.Secret)
	if err != nil {
		return model.FederationResult{}, err
	}

	// The peer holds a key this side does not think is current, which is what a
	// rotation looks like from either end until one call has confirmed it. The
	// previous key is the only other one it can be, so this is a single retry,
	// not a loop.
	if resp.Error != nil && resp.Error.Code == model.FederationAuthErrorCode && len(c.peer.PrevSecret) > 0 {
		resp, err = c.send(ctx, body, rid, c.peer.PrevSecret)
		if err != nil {
			return model.FederationResult{}, err
		}
	}

	if resp.Error != nil {
		return model.FederationResult{}, &model.FederationRPCError{Code: resp.Error.Code, Message: resp.Error.Message}
	}
	content := make([]model.FederationContent, len(resp.Result.Content))
	for i, c := range resp.Result.Content {
		content[i] = model.FederationContent{Type: c.Type, Text: c.Text}
	}
	return model.FederationResult{
		Content:           content,
		StructuredContent: resp.Result.StructuredContent,
		IsError:           resp.Result.IsError,
	}, nil
}

// send posts one already-marshalled request signed with the given key. The body
// is signed rather than merely accompanied by a signature, so the same bytes
// have to arrive for the peer to accept them.
func (c *Client) send(ctx context.Context, body []byte, rid string, secret []byte) (rpcResponse, error) {
	headers := map[string]string{
		"X-MCP-Federation-Depth": strconv.Itoa(c.peer.Depth + 1),
	}
	if len(secret) > 0 && c.peer.KID != "" {
		token, err := signOutbound(secret, c.peer.KID, c.peer.Issuer, rid, body)
		if err != nil {
			return rpcResponse{}, fmt.Errorf("sign federation request: %w", err)
		}
		headers["Authorization"] = "Bearer " + token
	}

	raw, err := c.postJSON(ctx, c.peer.KBURL, body, headers, c.timeout)
	if err != nil {
		return rpcResponse{}, err
	}

	var resp rpcResponse
	err = easyjson.Unmarshal(raw, &resp)
	if err != nil {
		return rpcResponse{}, fmt.Errorf("decode federation response: %w", err)
	}
	return resp, nil
}

// get is postJSON's read-only sibling: same client, same dialer, same limits,
// no body to send and none to sign.
func (c *Client) get(ctx context.Context, url string, headers map[string]string, timeout time.Duration) ([]byte, error) {
	return c.do(ctx, fasthttp.MethodGet, url, nil, headers, timeout)
}

func (c *Client) postJSON(ctx context.Context, url string, body []byte, headers map[string]string, timeout time.Duration) ([]byte, error) {
	return c.do(ctx, fasthttp.MethodPost, url, body, headers, timeout)
}

func (c *Client) do(
	ctx context.Context,
	method string,
	url string,
	body []byte,
	headers map[string]string,
	timeout time.Duration,
) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(url)
	req.Header.SetMethod(method)
	req.Header.SetContentType("application/json")
	// MCP Streamable HTTP requires clients to accept both media types; a peer
	// rejects the request outright without this.
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", userAgent)
	if len(body) > 0 {
		req.SetBody(body)
	}

	for key, value := range headers {
		req.Header.Set(key, value)
	}

	httpClient := c.http
	if httpClient == nil {
		httpClient = &fasthttp.Client{MaxResponseBodySize: model.FederationMaxResponseBody}
	}
	if err := httpClient.DoTimeout(req, resp, timeout); err != nil {
		return nil, fmt.Errorf("post json: %w", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return nil, &model.FederationHTTPError{Status: resp.StatusCode()}
	}

	return append([]byte(nil), resp.Body()...), nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	KID string `json:"kid"`
}

type jwtClaims struct {
	Iss string `json:"iss"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
	Rid string `json:"rid"`
	// Bh binds the request body to the signature. Without it the JWT authorises
	// a caller and says nothing about what they sent, so anything able to touch
	// the connection can rewrite the arguments inside the 30-second window. That
	// is untidy for a search and fatal for a call that carries a key.
	Bh string `json:"bh,omitempty"`
}

func signOutbound(secret []byte, kid, iss, rid string, body []byte) (string, error) {
	issuedAt := time.Now()
	headerJSON, err := json.Marshal(jwtHeader{Alg: "HS256", Typ: "JWT", KID: kid})
	if err != nil {
		return "", fmt.Errorf("marshal jwt header: %w", err)
	}
	digest := sha256.Sum256(body)
	claimsJSON, err := json.Marshal(jwtClaims{
		Iss: iss,
		Iat: issuedAt.Unix(),
		Exp: issuedAt.Add(30 * time.Second).Unix(),
		Rid: rid,
		Bh:  base64.RawURLEncoding.EncodeToString(digest[:]),
	})
	if err != nil {
		return "", fmt.Errorf("marshal jwt claims: %w", err)
	}

	unsigned := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	signature := hmacSHA256(secret, []byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func hmacSHA256(secret, payload []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return mac.Sum(nil)
}

// GrantedScope asks the peer to describe the pairing this side holds.
//
// A GET beside the tool endpoint rather than a tool on it: the question is about
// the pairing, not the content, and it grows by fields rather than by methods.
// It carries no body, so the signature binds none.
func (c *Client) GrantedScope(ctx context.Context) (model.FederationScope, error) {
	if c == nil || c.peer.KBURL == "" {
		return model.FederationScope{}, errors.New("federation peer url is empty")
	}

	rid := strconv.FormatInt(time.Now().UnixNano(), 10)

	raw, err := c.describe(ctx, rid, c.peer.Secret)
	// The peer holds the key this side rotated away from, which is what an
	// unconfirmed rotation looks like from here. One retry, not a loop.
	if err != nil && len(c.peer.PrevSecret) > 0 {
		raw, err = c.describe(ctx, rid, c.peer.PrevSecret)
	}
	if err != nil {
		return model.FederationScope{}, err
	}

	var scope model.FederationScope
	err = json.Unmarshal(raw, &scope)
	if err != nil {
		return model.FederationScope{}, fmt.Errorf("decode federation description: %w", err)
	}

	return scope, nil
}

func (c *Client) describe(ctx context.Context, rid string, secret []byte) ([]byte, error) {
	headers := map[string]string{"X-MCP-Federation-Depth": strconv.Itoa(c.peer.Depth + 1)}

	if len(secret) > 0 && c.peer.KID != "" {
		token, err := signOutbound(secret, c.peer.KID, c.peer.Issuer, rid, nil)
		if err != nil {
			return nil, fmt.Errorf("sign federation request: %w", err)
		}
		headers["Authorization"] = "Bearer " + token
	}

	return c.get(ctx, c.peer.KBURL+"/federation", headers, c.timeout)
}

// RotateSecret asks the peer to replace this pairing's shared key with the one
// carried here. It signs like every other call — current key first, previous on
// an auth refusal — which is what makes a retry after a lost response reach a
// peer that already applied the change.
func (c *Client) RotateSecret(ctx context.Context, params model.MCPRotateSecretParams) (model.FederationResult, error) {
	return c.callTool(ctx, model.RotateSecretTool, params)
}
