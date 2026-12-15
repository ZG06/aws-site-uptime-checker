package main

import (
	"ZG06/site-uptime-checker/db"
	"ZG06/site-uptime-checker/notify"
	"ZG06/site-uptime-checker/urlparser"
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sns"
)

type Result struct {
	URL        string
	StatusCode int
	Latency    time.Duration
	Err        error
}

type Config struct {
	AWS_REGION                   string
	S3_BUCKET                    string
	DB_HOST                      string
	DB_PORT                      string
	DB_NAME                      string
	DB_SECRET_ARN                string
	SNS_DAILY_REPORT_TOPIC_ARN   string
	SNS_WEBSITE_STATUS_TOPIC_ARN string
}

var maxConcurrency = 100
var maxTimeout = 15

func main() {
	// Load environment variables
	var err error
	appCfg, err := loadConfig()
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	filePath := flag.String("f", "", "a data file containing target URLs")
	methodFlag := flag.String("m", "GET", "specifies an HTTP request method to check the URLs (HEAD/GET)")
	concurrency := flag.Int("c", 10, fmt.Sprintf("maximum number of concurrent HTTP checks (1-%d)", maxConcurrency))
	timeout := flag.Int("t", 5, fmt.Sprintf("timeout for HTTP requests in seconds (1-%d)", maxTimeout))
	bucketKey := flag.String("key", "", "key for AWS S3 bucket")
	checkInterval := flag.Duration("interval", 5*time.Minute, "interval between uptime checks")
	reportInterval := flag.Duration("report-interval", 24*time.Hour, "interval between daily SNS reports")

	flag.Parse()

	method := strings.ToUpper(*methodFlag)
	// Check the HTTP request method and exit if it isn't GET or HEAD.
	if method != "GET" && method != "HEAD" {
		fmt.Println("Unsupported HTTP request method. Use HEAD or GET")
		os.Exit(1)
	}

	if *concurrency <= 0 || *concurrency > maxConcurrency {
		fmt.Printf("Concurrency limit (-c) must be between 1 and %d\n", maxConcurrency)
		os.Exit(1)
	}

	if *timeout <= 0 || *timeout > maxTimeout {
		fmt.Printf("Timeout limit (-t) must be between 1 and %d\n", maxTimeout)
		os.Exit(1)
	}

	// Exit if both a file path and a bucket key were provided.
	if *filePath == "" && *bucketKey == "" {
		fmt.Println("Must specify -key when not using -f")
		os.Exit(1)
	}

	// Exit if interval between checks is <= 0
	if *checkInterval <= 0 {
		fmt.Println("Check interval (-interval) must be greater than 0")
		os.Exit(1)
	}

	// Exit if interval between reports is <= 0
	if *reportInterval <= 0 {
		fmt.Println("Report interval (-report-interval) must be greater than 0")
		os.Exit(1)
	}

	store, err := db.Connect(ctx, appCfg.DB_HOST, appCfg.DB_NAME, appCfg.DB_PORT, appCfg.DB_SECRET_ARN)
	if err != nil {
		fmt.Printf("Couldn't connect to the database: %v\n", err)
		os.Exit(1)
	}

	defer store.Close()

	// Load AWS region and credentials.
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(appCfg.AWS_REGION),
	)
	if err != nil {
		fmt.Printf("Couldn't load AWS region and credentials: %v\n", err)
		os.Exit(1)
	}

	// Create an S3 client.
	s3Client := s3.NewFromConfig(cfg)

	// Create an SNS client.
	snsClient := sns.NewFromConfig(cfg)

	var data []byte

	if *filePath != "" {
		// If local file path provided, read from it.
		data, err = urlparser.ReadFile(*filePath)
	} else {
		// Otherwise, read from the provided S3 bucket under config/.
		key := "config/" + strings.TrimPrefix(*bucketKey, "config/")
		data, err = urlparser.FetchS3Data(ctx, appCfg.S3_BUCKET, key, s3Client)
	}

	if err != nil {
		fmt.Println("Error reading file", err)
		os.Exit(1)
	}

	urls, err := urlparser.ParseJSON(data)
	if err != nil {
		fmt.Println("Error parsing URLs from JSON file", err)
		os.Exit(1)
	}

	// Create a custom http client with the specified timeout
	client := &http.Client{
		Timeout: time.Duration(*timeout) * time.Second,
	}

	// Set isUp status to true for the first check cycle
	lastUpStatus := make(map[string]bool, len(urls))
	for _, u := range urls {
		lastUpStatus[u] = true
	}

	runCheckCycle(ctx, store, urls, client, method, *concurrency, lastUpStatus, appCfg.SNS_WEBSITE_STATUS_TOPIC_ARN, snsClient)

	checkTicker := time.NewTicker(*checkInterval)
	defer checkTicker.Stop()

	reportTicker := time.NewTicker(time.Minute)
	defer reportTicker.Stop()

	lastSent, err := store.GetLastSentAt(ctx)
	if err != nil {
		log.Printf("Failed to get last report timestamp: %v", err)
		return
	}

	for {
		select {
		case <-checkTicker.C:
			runCheckCycle(ctx, store, urls, client, method, *concurrency, lastUpStatus, appCfg.SNS_WEBSITE_STATUS_TOPIC_ARN, snsClient)
		case <-reportTicker.C:
			if lastSent.IsZero() || time.Since(lastSent) >= *reportInterval {
				if err := runDailyReport(ctx, store, appCfg.SNS_DAILY_REPORT_TOPIC_ARN, appCfg.S3_BUCKET, s3Client, snsClient); err != nil {
					log.Printf("Failed to send daily report (will retry next tick): %v", err)
				} else {
					if err := store.UpdateLastSentAt(ctx); err != nil {
						log.Printf("Report sent, but failed to persist timestamp: %v", err)
					}
					lastSent = time.Now()
					if err := store.PruneOldRows(ctx); err != nil {
						log.Printf("Failed to prune old rows from the database: %v", err)
					}
				}
			}
		case <-ctx.Done():
			log.Println("Shutting down gracefully...")
			return
		}
	}
}

func checkURL(ctx context.Context, url, method string, client *http.Client) Result {
	var result Result
	// Save
	result.URL = url

	// Create a request with the specified method
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		result.Err = err
		return result
	}

	// Start the timer.
	startTime := time.Now()
	// Execute the HTTP request.
	res, err := client.Do(req)
	// Stop the timer and calculate how long it took to execute the request.
	result.Latency = time.Since(startTime).Round(time.Millisecond)

	if err != nil {
		result.Err = err
		return result
	}

	// Close the *http.Response body.
	defer res.Body.Close()

	// Save the status code from the response.
	result.StatusCode = res.StatusCode

	return result
}

func loadConfig() (Config, error) {
	config := Config{
		AWS_REGION:                   os.Getenv("AWS_REGION"),
		S3_BUCKET:                    os.Getenv("S3_BUCKET"),
		DB_HOST:                      os.Getenv("DB_HOST"),
		DB_PORT:                      os.Getenv("DB_PORT"),
		DB_NAME:                      os.Getenv("DB_NAME"),
		DB_SECRET_ARN:                os.Getenv("DB_SECRET_ARN"),
		SNS_DAILY_REPORT_TOPIC_ARN:   os.Getenv("SNS_DAILY_REPORT_TOPIC_ARN"),
		SNS_WEBSITE_STATUS_TOPIC_ARN: os.Getenv("SNS_WEBSITE_STATUS_TOPIC_ARN"),
	}

	v := reflect.ValueOf(config)

	for i := range v.NumField() {
		value := v.Field(i)

		if len(value.String()) == 0 {
			return config, fmt.Errorf("%s cannot be empty", v.Type().Field(i).Name)
		}
	}

	return config, nil
}

func toCheckRecords(results []Result, checkedAt time.Time) []db.CheckRecord {
	records := make([]db.CheckRecord, 0, len(results))

	for _, r := range results {
		var errMsg string
		if r.Err != nil {
			errMsg = r.Err.Error()
		}

		records = append(records, db.CheckRecord{
			URL:        r.URL,
			StatusCode: r.StatusCode,
			LatencyMs:  r.Latency.Milliseconds(),
			IsUp:       r.Err == nil && r.StatusCode >= 200 && r.StatusCode < 400,
			ErrMsg:     errMsg,
			CheckedAt:  checkedAt,
		})
	}

	return records
}

func runCheckCycle(ctx context.Context, store *db.Store, urls []string, client *http.Client, method string, concurrency int, lastUpStatus map[string]bool, websiteStatusTopicARN string, snsClient *sns.Client) {
	var results = make(chan Result, len(urls))

	var wg sync.WaitGroup

	// Create a semaphore channel to allocate N 0-byte slots
	// to only allow N goroutines at a time.
	var sem = make(chan struct{}, concurrency)

	// Spawn worker goroutines.
	for _, url := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()

			// Acquire slot (blocks until space is available).
			sem <- struct{}{}
			// Release slot at the end of the goroutine.
			// Using this instead of just <-sem under checkURL, because it's guaranteed
			// to run, even if checkURL panics.
			defer func() { <-sem }()

			results <- checkURL(ctx, url, method, client)
		}()
	}

	// Close goroutines
	go func() {
		wg.Wait()
		close(results)
	}()

	var finalResults []Result
	for res := range results {
		finalResults = append(finalResults, res)
	}

	records := toCheckRecords(finalResults, time.Now().UTC())

	var downSites []db.CheckRecord
	for _, r := range records {
		if !r.IsUp && lastUpStatus[r.URL] {
			downSites = append(downSites, r)
		}
		lastUpStatus[r.URL] = r.IsUp
	}

	err := store.InsertResults(ctx, records)
	if err != nil {
		log.Print(err)
	}

	if len(downSites) > 0 {
		if err = notify.SendDownAlert(ctx, websiteStatusTopicARN, downSites, snsClient); err != nil {
			log.Print(err)
		}
	}
}

func runDailyReport(ctx context.Context, store *db.Store, reportTopicARN, bucketName string, s3Client *s3.Client, snsClient *sns.Client) error {
	report, err := store.GetDailySummary(ctx)
	if err != nil {
		return err
	}

	objectName := time.Now().UTC().Format("reports/2006-01-02.txt")

	err = notify.PublishDailyReport(ctx, reportTopicARN, report, bucketName, objectName, s3Client, snsClient)
	if err != nil {
		return err
	}

	return nil
}
