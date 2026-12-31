package minio

import (
	"context"
	"net/url"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
	"github.com/pkg/errors"
)

func cacheKey(conf *Config) Config {
	return *conf
}

type Config struct {
	BucketName      string `yaml:"bucket-name"`
	Endpoint        string `yaml:"endpoint"`
	Region          string `yaml:"region"`
	AccessKeyID     string `yaml:"access-key-id"`
	AccessKeySecret string `yaml:"access-key-secret"`
	CustomPath      string `yaml:"custom-path"`
}

type MinIO struct {
	S3Client        *s3.Client
	TransferManager *transfermanager.Client
	Config          *Config
	isGCS           bool
}

var clients = make(map[Config]*MinIO)
var clientsMu sync.Mutex

func NewClient(conf *Config) (*MinIO, error) {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	snapshot := *conf
	conf = &snapshot

	key := cacheKey(conf)
	if clients[key] != nil {
		return clients[key], nil
	}

	cfg, err := config.LoadDefaultConfig(context.TODO(),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(conf.AccessKeyID, conf.AccessKeySecret, "")),
		config.WithRegion(conf.Region),
	)

	if err != nil {
		return nil, errors.Wrap(err, "minio")
	}

	clients[key] = newClient(cfg, conf)
	return clients[key], nil
}

func newClient(cfg aws.Config, conf *Config) *MinIO {
	// Only the global GCS XML endpoint on the standard HTTPS port has been verified.
	endpoint, err := url.Parse(conf.Endpoint)
	isGCS := err == nil && endpoint.Scheme == "https" &&
		strings.EqualFold(endpoint.Hostname(), "storage.googleapis.com") &&
		(endpoint.Port() == "" || endpoint.Port() == "443")

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		o.BaseEndpoint = aws.String(conf.Endpoint)
		if isGCS {
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.APIOptions = append(o.APIOptions, configureGCSRequest)
		}
	})
	manager := transfermanager.New(client, func(o *transfermanager.Options) {
		if isGCS {
			// Transfer Manager overrides the S3 setting and otherwise adds a CRC32 trailer.
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		}
	})
	return &MinIO{S3Client: client, TransferManager: manager, Config: conf, isGCS: isGCS}
}

func configureGCSRequest(stack *middleware.Stack) error {
	// The SDK's presigner already removed the encoding middleware and replaced Signing.
	if _, presigning := stack.Finalize.Get((*v4.PresignHTTPRequestMiddleware)(nil).ID()); presigning {
		return nil
	}

	// GCS can append gzip(gfe) before verification. Keep identity on the wire, not in SignedHeaders.
	// https://github.com/aws/aws-sdk-go-v2/issues/1816
	encoding, err := stack.Finalize.Remove("DisableAcceptEncodingGzip")
	if err != nil {
		return err
	}
	if err := stack.Finalize.Insert(encoding, "Signing", middleware.After); err != nil {
		return err
	}

	if stack.ID() != "PutObject" && stack.ID() != "UploadPart" {
		return nil
	}
	// Sign the payload instead of using an aws-chunked checksum trailer. Direct S3
	// uploads need a seekable body; Transfer Manager buffers each object or part.
	hash := &v4.ComputePayloadSHA256{}
	_, err = stack.Finalize.Swap(hash.ID(), hash)
	return err
}
