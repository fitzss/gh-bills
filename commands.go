package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"bytes"
	"time"
)

func (a *app) cmdWork(rest []string) (int, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get("https://gitbills.com/work.json")
	if err != nil {
		a.out(fmt.Sprintf("error: %v\n", err))
		return 1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		a.out(fmt.Sprintf("error: status %d\n", resp.StatusCode))
		return 1, fmt.Errorf("status %d", resp.StatusCode)
	}
	var data map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		a.out(fmt.Sprintf("decode error: %v\n", err))
		return 1, err
	}
	a.out(fmt.Sprintf("Work feed: %v\n", data))
	return 0, nil
}

func (a *app) cmdSelfVouch(rest []string) (int, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	payload := map[string]string{"pr_ref": "fitzss/gh-bills#3", "github_login": "serikvsah-lang"}
	b, _ := json.Marshal(payload)
	resp, err := client.Post("https://gitbills.com/pilot/v1/gitbills/self-vouch", "application/json", bytes.NewBuffer(b))
	if err != nil {
		a.out(fmt.Sprintf("error: %v\n", err))
		return 1, err
	}
	defer resp.Body.Close()
	a.out(fmt.Sprintf("Self-vouch status: %d\n", resp.StatusCode))
	return 0, nil
}
