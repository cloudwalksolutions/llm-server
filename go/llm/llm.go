package llm

import (
	"net/http"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	adkmodel "google.golang.org/adk/v2/model"
)

type LLM = adkmodel.LLM
type LLMRequest = adkmodel.LLMRequest
type LLMResponse = adkmodel.LLMResponse

const (
	httpMaxRetries   = 5
	httpRetryWaitMin = time.Second
	httpRetryWaitMax = 30 * time.Second
)

func ResilientHTTPClient() *http.Client {
	return NewRetryingHTTPClient(httpMaxRetries, httpRetryWaitMin, httpRetryWaitMax)
}

func NewRetryingHTTPClient(maxRetries int, waitMin, waitMax time.Duration) *http.Client {
	rc := retryablehttp.NewClient()
	rc.RetryMax = maxRetries
	rc.RetryWaitMin = waitMin
	rc.RetryWaitMax = waitMax
	rc.Logger = nil
	return rc.StandardClient()
}
