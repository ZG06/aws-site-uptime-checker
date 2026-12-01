package db

import (
	"context"
	"encoding/json"

	"github.com/aws/aws-secretsmanager-caching-go/v2/secretcache"
)

var secretCache, _ = secretcache.New()

type dbCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func fetchCredentials(ctx context.Context, secretARN string) (dbCredentials, error) {

	var creds dbCredentials

	result, err := secretCache.GetSecretStringWithContext(ctx, secretARN)
	if err != nil {
		return creds, err
	}

	if err = json.Unmarshal([]byte(result), &creds); err != nil {
		return creds, err
	}

	return creds, nil
}
