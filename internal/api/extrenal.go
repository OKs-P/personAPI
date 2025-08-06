package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"personAPI/internal/config"
	"personAPI/internal/logger"

	"github.com/sony/gobreaker"
	"go.uber.org/zap"
)

const (
	maxRetries     = 3
	initialTimeout = 1 * time.Second
	maxTimeout     = 5 * time.Second
)

var (
	ErrAPIUnavailable   = errors.New("external API unavailable")
	ErrInvalidResponse  = errors.New("invalid API response")
	ErrUnexpectedStatus = errors.New("unexpected status code")
	ErrRateLimited      = errors.New("rate limit exceeded")
	ErrTimeout          = errors.New("request timeout")
)

type APIProvider interface {
	GetAge(ctx context.Context, name string) (int, error)
	GetGender(ctx context.Context, name string) (string, error)
	GetNationality(ctx context.Context, name string) (string, error)
}

type APIError struct {
	URL         string
	Method      string
	StatusCode  int
	Response    string
	InternalErr error
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API call failed: %s %s (status: %d). Response: %s. Internal: %v",
		e.Method, e.URL, e.StatusCode, e.Response, e.InternalErr)
}

func (e *APIError) Unwrap() error {
	return e.InternalErr
}

type externalAPI struct {
	client  *http.Client
	baseURL string
	cb      *gobreaker.CircuitBreaker
	logger  *zap.Logger
}

func newExternalAPI(client *http.Client, baseURL string, cb *gobreaker.CircuitBreaker) *externalAPI {
	return &externalAPI{
		client:  client,
		baseURL: baseURL,
		cb:      cb,
		logger:  logger.Log,
	}
}

func (api *externalAPI) callAPI(ctx context.Context, endpoint string, params url.Values, result interface{}) error {
	u := fmt.Sprintf("%s/%s?%s", api.baseURL, endpoint, params.Encode())

	res, err := api.cb.Execute(func() (interface{}, error) {
		return nil, api.callWithRetry(ctx, u, result)
	})

	if err != nil {
		return err
	}
	if res != nil {
		return res.(error)
	}
	return nil
}

func (api *externalAPI) callWithRetry(ctx context.Context, url string, result interface{}) error {
	var lastErr error
	timeout := initialTimeout

	for i := 0; i < maxRetries; i++ {
		select {
		case <-ctx.Done():
			api.logger.Warn("Context cancelled during API call",
				zap.String("url", url),
				zap.Error(ctx.Err()))
			return fmt.Errorf("%w: %v", ErrTimeout, ctx.Err())
		default:
		}

		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			api.logger.Error("Failed to create request",
				zap.String("url", url),
				zap.Error(err))
			return fmt.Errorf("failed to create request: %w", err)
		}

		api.logger.Debug("Making API request",
			zap.String("url", url),
			zap.Int("attempt", i+1))

		start := time.Now()
		resp, err := api.client.Do(req)
		duration := time.Since(start)

		if err != nil {
			lastErr = &APIError{
				URL:         url,
				Method:      "GET",
				InternalErr: err,
			}

			api.logger.Warn("API request failed",
				zap.String("url", url),
				zap.Int("attempt", i+1),
				zap.Duration("duration", duration),
				zap.Error(err))

			time.Sleep(timeout)
			timeout = minDuration(timeout*2, maxTimeout)
			continue
		}

		defer func() {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("failed to read response: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			lastErr = &APIError{
				URL:        url,
				Method:     "GET",
				StatusCode: resp.StatusCode,
				Response:   string(body),
			}

			if resp.StatusCode == http.StatusTooManyRequests {
				return fmt.Errorf("%w: %s", ErrRateLimited, url)
			}

			if resp.StatusCode >= 500 {
				time.Sleep(timeout)
				timeout = minDuration(timeout*2, maxTimeout)
				continue
			}
			return lastErr
		}

		if err := json.Unmarshal(body, result); err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}
		return nil
	}
	return fmt.Errorf("max retries exceeded for %s: %w", url, lastErr)
}

type AgeAPI struct {
	*externalAPI
}

func (a *AgeAPI) GetAge(ctx context.Context, name string) (int, error) {
	type response struct {
		Age   int    `json:"age"`
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	var res response
	params := url.Values{"name": []string{name}}
	if err := a.callAPI(ctx, "", params, &res); err != nil {
		return 0, fmt.Errorf("age API failed: %w", err)
	}

	if res.Age <= 0 {
		return 0, fmt.Errorf("%w: invalid age %d", ErrInvalidResponse, res.Age)
	}
	return res.Age, nil
}

type GenderAPI struct {
	*externalAPI
}

func (g *GenderAPI) GetGender(ctx context.Context, name string) (string, error) {
	type response struct {
		Gender      string  `json:"gender"`
		Probability float64 `json:"probability"`
		Count       int     `json:"count"`
	}

	var res response
	params := url.Values{"name": []string{name}}
	if err := g.callAPI(ctx, "", params, &res); err != nil {
		return "", fmt.Errorf("gender API failed: %w", err)
	}

	if res.Gender == "" {
		return "", fmt.Errorf("%w: empty gender", ErrInvalidResponse)
	}
	return res.Gender, nil
}

type NationalityAPI struct {
	*externalAPI
}

func (n *NationalityAPI) GetNationality(ctx context.Context, name string) (string, error) {
	type country struct {
		CountryID   string  `json:"country_id"`
		Probability float64 `json:"probability"`
	}
	type response struct {
		Country []country `json:"country"`
		Name    string    `json:"name"`
	}

	var res response
	params := url.Values{"name": []string{name}}
	if err := n.callAPI(ctx, "", params, &res); err != nil {
		return "", fmt.Errorf("nationality API failed: %w", err)
	}

	if len(res.Country) == 0 {
		return "", fmt.Errorf("%w: no countries data", ErrInvalidResponse)
	}
	return res.Country[0].CountryID, nil
}

type ExternalAPIClient struct {
	ageAPI         *AgeAPI
	genderAPI      *GenderAPI
	nationalityAPI *NationalityAPI
}

func NewExternalAPIClient(cfg *config.Config) APIProvider {
	client := &http.Client{
		Timeout: cfg.HTTPTimeout,
		Transport: &http.Transport{
			MaxIdleConns:        10,
			IdleConnTimeout:     30 * time.Second,
			MaxIdleConnsPerHost: 5,
		},
	}

	cbSettings := gobreaker.Settings{
		Name:        "ExternalAPI",
		MaxRequests: 5,
		Interval:    30 * time.Second,
		Timeout:     1 * time.Minute,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.Requests >= 3 &&
				float64(counts.TotalFailures)/float64(counts.Requests) >= 0.6
		},
		OnStateChange: func(name string, from, to gobreaker.State) {
			logger.Log.Warn("Circuit breaker state changed",
				zap.String("name", name),
				zap.String("from", from.String()),
				zap.String("to", to.String()))
		},
	}

	cb := gobreaker.NewCircuitBreaker(cbSettings)

	return &ExternalAPIClient{
		ageAPI: &AgeAPI{
			externalAPI: newExternalAPI(client, cfg.ExternalAPI.AgifyURL, cb),
		},
		genderAPI: &GenderAPI{
			externalAPI: newExternalAPI(client, cfg.ExternalAPI.GenderizeURL, cb),
		},
		nationalityAPI: &NationalityAPI{
			externalAPI: newExternalAPI(client, cfg.ExternalAPI.NationalizeURL, cb),
		},
	}
}

func (c *ExternalAPIClient) GetAge(ctx context.Context, name string) (int, error) {
	return c.ageAPI.GetAge(ctx, name)
}

func (c *ExternalAPIClient) GetGender(ctx context.Context, name string) (string, error) {
	return c.genderAPI.GetGender(ctx, name)
}

func (c *ExternalAPIClient) GetNationality(ctx context.Context, name string) (string, error) {
	return c.nationalityAPI.GetNationality(ctx, name)
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
