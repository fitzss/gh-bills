package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

func (a *app) cmdWork(rest []string) (int, error) {
	resp, err := http.Get("https://gitbills.com/work.json")
	if err != nil {
		fmt.Println("Error:", err)
		return 1, nil
	}
	defer resp.Body.Close()
	var data map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&data)
	fmt.Println("Work feed fetched")
	return 0, nil
}

func (a *app) cmdSelfVouch(rest []string) (int, error) {
	fmt.Println("Self-vouch command")
	return 0, nil
}
