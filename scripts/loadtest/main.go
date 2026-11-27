package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"uuid"
)

const demoWalletID = "00000000-0000-4000-8000-000000000001"

type response struct {
	status  int
	err     error
	latency time.Duration
}

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:8080", "wallet API base URL")
	walletID := flag.String("wallet", demoWalletID, "target wallet UUID with no concurrent writers")
	rps := flag.Int("rps", 1000, "requests per second")
	duration := flag.Duration("duration", 10*time.Second, "time to send requests")
	concurrency := flag.Int("concurrency", 512, "maximum outstanding requests")
	timeout := flag.Duration("timeout", 5*time.Second, "per-request timeout")
	replayEvery := flag.Int("replay-every", 0, "repeat the previous idempotency key every N requests, or 0 to disable")
	flag.Parse()

	if *rps <= 0 || *duration <= 0 || *concurrency <= 0 || *timeout <= 0 || *replayEvery < 0 || *replayEvery == 1 {
		fmt.Fprintln(os.Stderr, "invalid load test settings")
		os.Exit(1)
	}
	id, err := uuid.Parse(*walletID)
	if err != nil || id == uuid.Nil() {
		fmt.Fprintln(os.Stderr, "wallet must be a nonzero UUID")
		os.Exit(1)
	}
	count := float64(*rps) * duration.Seconds()
	if count < 1 || count > 1_000_000 {
		fmt.Fprintln(os.Stderr, "choose a rate and duration that produce 1 to 1,000,000 requests")
		os.Exit(1)
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns, transport.MaxIdleConnsPerHost = *concurrency, *concurrency
	client := &http.Client{Transport: transport, Timeout: *timeout}
	defer client.CloseIdleConnections()
	url := strings.TrimRight(*baseURL, "/")
	if err := run(client, url, id.String(), *rps, int(count), *concurrency, *replayEvery); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(client *http.Client, baseURL, walletID string, rps, total, concurrency, replayEvery int) error {
	readURL := baseURL + "/api/v1/wallets/" + walletID
	before, err := readBalance(client, readURL)
	if err != nil {
		return fmt.Errorf("read starting balance: %w", err)
	}
	postURL := baseURL + "/api/v1/wallet"
	body := fmt.Appendf(nil, `{"walletId":%q,"operationType":"DEPOSIT","amount":1}`, walletID)

	results := make(chan response, total)
	inFlight := make(chan struct{}, concurrency)
	start := time.Now()
	sent, skipped, unique := 0, 0, 0
	var key uuid.UUID
	for index := range total {
		planned := start.Add(time.Second * time.Duration(index) / time.Duration(rps))
		if delay := time.Until(planned); delay > 0 {
			time.Sleep(delay)
		}
		if replayEvery == 0 || (index+1)%replayEvery != 0 {
			key = uuid.New()
			unique++
		}
		select {
		case inFlight <- struct{}{}:
			sent++
			go func(id uuid.UUID) {
				defer func() { <-inFlight }()
				status, err := deposit(client, postURL, id.String(), body)
				results <- response{status: status, err: err, latency: time.Since(planned)}
			}(key)
		default:
			skipped++
		}
	}

	var ok, serverErrors, otherErrors, timeouts int
	var firstError error
	latencies := make([]time.Duration, 0, sent)
	for range sent {
		res := <-results
		latencies = append(latencies, res.latency)
		if res.err != nil {
			if firstError == nil {
				firstError = res.err
			}
			var timeoutErr net.Error
			if errors.As(res.err, &timeoutErr) && timeoutErr.Timeout() {
				timeouts++
				continue
			}
		}
		switch {
		case res.status >= 500:
			serverErrors++
		case res.err != nil || res.status != http.StatusOK:
			otherErrors++
			if firstError == nil {
				firstError = fmt.Errorf("POST returned HTTP %d", res.status)
			}
		default:
			ok++
		}
	}
	wallTime := time.Since(start)
	slices.Sort(latencies)
	var p95 time.Duration
	if len(latencies) > 0 {
		p95 = latencies[(len(latencies)*95+99)/100-1]
	}

	after, err := readBalance(client, readURL)
	if err != nil {
		return fmt.Errorf("read ending balance: %w", err)
	}
	expected := new(big.Int).Add(before, big.NewInt(int64(unique)))
	fmt.Printf("target_rps=%d scheduled=%d sent=%d ok=%d 5xx=%d errors=%d timeouts=%d skipped=%d p95=%s elapsed=%s\n",
		rps, total, sent, ok, serverErrors, otherErrors, timeouts, skipped, p95.Round(time.Microsecond), wallTime.Round(time.Millisecond))
	fmt.Printf("initial_balance=%s actual_balance=%s expected_balance=%s unique_operations=%d\n",
		before, after, expected, unique)
	if ok != total || after.Cmp(expected) != 0 {
		if firstError != nil {
			return fmt.Errorf("load check failed: %w", firstError)
		}
		return errors.New("load check failed: missing successful requests or incorrect final balance")
	}
	return nil
}

func deposit(client *http.Client, url, key string, body []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

func readBalance(client *http.Client, url string) (*big.Int, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Balance json.Number `json:"balance"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	balance, ok := new(big.Int).SetString(payload.Balance.String(), 10)
	if !ok {
		return nil, errors.New("response balance must be an integer")
	}
	return balance, nil
}
