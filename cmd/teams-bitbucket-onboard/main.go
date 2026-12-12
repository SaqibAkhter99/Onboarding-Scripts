// teams-bitbucket-onboard is the Teams/Bitbucket counterpart to
// cmd/onboard-azure. It adds an existing Bitbucket Data Center user to a group
// and optionally posts the result to a Microsoft Teams incoming-workflow/webhook URL.
//
// It targets Bitbucket Data Center/Server. Bitbucket Cloud user provisioning is
// organization-specific and should be performed through Atlassian Administration
// (or its configured SCIM/identity process), not this Data Center endpoint.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	baseURL := flag.String("bitbucket-url", "", "Bitbucket Data Center base URL, e.g. https://bitbucket.example.com (required)")
	group := flag.String("bitbucket-group", "", "existing Bitbucket group (required)")
	user := flag.String("bitbucket-user", "", "Bitbucket username, usually not an email address (required)")
	apply := flag.Bool("apply", false, "perform the Bitbucket group change; otherwise print the plan")
	flag.Parse()

	if *baseURL == "" || *group == "" || *user == "" {
		fail("--bitbucket-url, --bitbucket-group, and --bitbucket-user are required")
	}
	parsed, err := url.Parse(*baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(*baseURL, "#") {
		fail("--bitbucket-url must be an HTTPS base URL")
	}
	teamsWebhook := os.Getenv("TEAMS_WEBHOOK_URL")
	if teamsWebhook != "" && !isHTTPS(teamsWebhook) {
		fail("TEAMS_WEBHOOK_URL must be an HTTPS URL")
	}

	fmt.Printf("Request: add Bitbucket user %q to group %q at %s\n", *user, *group, parsed.Host)
	if !*apply {
		fmt.Println("DRY RUN: no Bitbucket changes or Teams notifications will be made.")
		fmt.Println("Would: check membership and, if absent, POST /rest/api/1.0/admin/groups/add-users to Bitbucket Data Center")
		if teamsWebhook != "" {
			fmt.Println("Would: notify Teams after a new addition.")
		}
		fmt.Println("Re-run with --apply after reviewing the request.")
		fmt.Println("RESULT: dry run")
		return
	}

	token := os.Getenv("BITBUCKET_TOKEN")
	if token == "" {
		fail("BITBUCKET_TOKEN must contain a Bitbucket Data Center personal access token")
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	added, err := ensureMember(client, strings.TrimRight(*baseURL, "/"), token, *group, *user)
	if err != nil {
		fail("%v", err)
	}
	if !added {
		fmt.Println("RESULT: no changes")
		return
	}

	message := fmt.Sprintf("Onboarding complete: Bitbucket user %s added to group %s.", *user, *group)
	fmt.Println(message)
	if teamsWebhook != "" {
		if err := postTeams(client, teamsWebhook, message); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Bitbucket change succeeded, but Teams notification failed: %v\n", err)
			fmt.Println("RESULT: applied; notification failed")
			os.Exit(2)
		}
		fmt.Println("Teams notification sent.")
	}
	fmt.Println("RESULT: applied")
}

type memberPage struct {
	Values []struct {
		Name string `json:"name"`
	} `json:"values"`
	Last *bool `json:"isLastPage"`
	Next int   `json:"nextPageStart"`
}

func ensureMember(client *http.Client, base, token, group, user string) (bool, error) {
	endpoint := base + "/rest/api/1.0/admin/groups/"
	// Bitbucket's filter also matches display names and email addresses.
	for start := 0; ; {
		q := url.Values{"context": {group}, "filter": {user}, "start": {strconv.Itoa(start)}}
		var page memberPage
		if err := bitbucket(client, endpoint+"more-members?"+q.Encode(), token, nil, &page); err != nil {
			return false, err
		}
		if page.Last == nil || page.Values == nil {
			return false, fmt.Errorf("invalid membership page")
		}
		for _, m := range page.Values {
			if m.Name == "" {
				return false, fmt.Errorf("missing Bitbucket username")
			}
			if strings.EqualFold(m.Name, user) {
				return false, nil
			}
		}
		if *page.Last {
			break
		}
		if page.Next <= start {
			return false, fmt.Errorf("invalid membership pagination")
		}
		start = page.Next
	}
	data, _ := json.Marshal(map[string]any{"group": group, "users": []string{user}})
	if err := bitbucket(client, endpoint+"add-users", token, data, nil); err != nil {
		return false, err
	}
	return true, nil
}

func bitbucket(client *http.Client, endpoint, token string, data []byte, page *memberPage) error {
	method := http.MethodGet
	if page == nil {
		method = http.MethodPost
	}
	req, err := http.NewRequest(method, endpoint, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid Bitbucket request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if page == nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Bitbucket %s transport failed", method)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Bitbucket %s returned HTTP %d", method, res.StatusCode)
	}
	if page != nil {
		body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if err != nil || json.Unmarshal(body, page) != nil {
			return fmt.Errorf("invalid Bitbucket membership response")
		}
	}
	return nil
}

func postTeams(client *http.Client, webhook, message string) error {
	payload, _ := json.Marshal(map[string]string{"text": message})
	request, err := http.NewRequest(http.MethodPost, webhook, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("invalid Teams request")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Teams transport failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("Teams returned HTTP %d", response.StatusCode)
	}
	return nil
}

func isHTTPS(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "Error: "+format+"\n", args...)
	os.Exit(1)
}
