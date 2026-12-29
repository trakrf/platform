package cs463

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
)

// SetCloudServerLogin changes the username and password of one CloudServer
// entry, and nothing else on it, through the web UI's Modify form: it reads the
// entry's form, sends every field back with the two changed, and expects the
// page's success marker. It holds the web session only for that long.
//
// This is the one path the reader's own app acts on. Measured on a CS463: it
// closes its MQTT client and is connected on the new login about half a second
// later, with no restart, event toggle or reboot. An edit of the CloudServer
// file is not picked up at all.
//
// The form page holds the entry's current password in plain text, so no error
// from here carries any part of a response body.
func (c *Client) SetCloudServerLogin(ctx context.Context, serverID, username, password string) error {
	// The logout runs on its own deadline, and after a failed login too (its
	// reply may be what was lost): a session left held makes the next login busy.
	defer func() {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultTimeout)
		defer cancel()
		_ = c.LogoutServlet(lctx)
	}()
	if err := c.LoginServlet(ctx); err != nil {
		return fmt.Errorf("cs463: servlet form login: %w", err)
	}

	page := c.baseURL + "/CloudServerDetail"
	body, err := c.servletPage(ctx, http.MethodGet, page+"?"+url.Values{"serverid": {serverID}}.Encode(), nil)
	if err != nil {
		return err
	}
	form, err := formFields(body)
	if err != nil {
		return fmt.Errorf("cs463: parse the CloudServer form: %w", err)
	}
	if form.Get("serverid") != serverID || !form.Has("username") || !form.Has("password") {
		return fmt.Errorf("cs463: the reader served no CloudServer form for %q (does the entry exist, and may this web user change cloud servers?)", serverID)
	}
	form.Set("username", username)
	form.Set("password", password)

	body, err = c.servletPage(ctx, http.MethodPost, page, form)
	if err != nil {
		return fmt.Errorf("%w: %w", credential.ErrUnanswered, err)
	}
	if !strings.Contains(body, successMarker) {
		return fmt.Errorf("cs463: CloudServer write not confirmed (no %q marker in the reply; a web user with the CloudServer right below 3 gets this)", successMarker)
	}
	return nil
}

// servletPage requests a web-UI page with the session cookie and returns its
// body. Its errors never include the body.
func (c *Client) servletPage(ctx context.Context, method, target string, form url.Values) (string, error) {
	var payload io.Reader
	if form != nil {
		payload = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return "", fmt.Errorf("cs463: build servlet request: %w", err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("cs463: servlet request to %s: %w", c.baseURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("cs463: read servlet response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("cs463: servlet returned status %d", resp.StatusCode)
	}
	return string(body), nil
}

// formFields returns what a browser would submit for the page's form as it was
// served: every named input, a checkbox only when checked, and each select's
// selected option (its first when none is marked). File inputs and buttons are
// left out.
func formFields(page string) (url.Values, error) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			name, named := attr(n, "name")
			switch {
			case n.Data == "input" && named:
				value, _ := attr(n, "value")
				typ, _ := attr(n, "type")
				switch strings.ToLower(typ) {
				case "file", "submit", "button", "reset", "image":
				case "checkbox", "radio":
					if _, checked := attr(n, "checked"); checked {
						form.Add(name, value)
					}
				default:
					form.Add(name, value)
				}
			case n.Data == "select" && named:
				form.Add(name, selectedOption(n))
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return form, nil
}

func selectedOption(sel *html.Node) string {
	first, found := "", false
	for o := sel.FirstChild; o != nil; o = o.NextSibling {
		if o.Type != html.ElementNode || o.Data != "option" {
			continue
		}
		value, _ := attr(o, "value")
		if _, selected := attr(o, "selected"); selected {
			return value
		}
		if !found {
			first, found = value, true
		}
	}
	return first
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}
