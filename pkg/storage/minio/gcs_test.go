package minio

import (
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gcsEndpoint = "https://storage.googleapis.com"

func uploadResponse(status int, xml string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(xml))}
}

// Capture requests after SDK serialization and signing, without contacting the endpoint.
func signingClient(t *testing.T, endpoint string, gcs bool, respond func(*http.Request, []byte) *http.Response) *MinIO {
	t.Helper()
	creds := credentials.NewStaticCredentialsProvider("test", "secret", "")
	cfg := aws.Config{
		Region:                     "us-west1",
		Credentials:                creds,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenSupported,
		Retryer: func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.MaxAttempts = 2
				o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
			})
		},
		HTTPClient: smithyhttp.ClientDoFunc(func(r *http.Request) (*http.Response, error) {
			var body []byte
			if r.Body != nil {
				defer r.Body.Close()
				var err error
				body, err = io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
			}
			_, fields, ok := strings.Cut(r.Header.Get("Authorization"), "SignedHeaders=")
			assert.True(t, ok)
			list, _, _ := strings.Cut(fields, ",")
			signed := strings.Split(list, ";")
			assert.Contains(t, signed, "host")
			assert.Equal(t, !gcs, slices.Contains(signed, "accept-encoding"))
			assert.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
			if gcs {
				assert.Empty(t, r.Header.Get("X-Amz-Trailer"))
				assert.Empty(t, r.Header.Get("X-Amz-Sdk-Checksum-Algorithm"))
				assert.NotContains(t, r.Header.Get("Content-Encoding"), "aws-chunked")
				for name := range r.Header {
					assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-amz-checksum-"), name)
				}
				assert.Contains(t, signed, "x-amz-content-sha256")
				assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256(body)), r.Header.Get("X-Amz-Content-Sha256"))
				assertGCSSignature(t, r, signed, creds)
			}
			resp := respond(r, body)
			resp.Request = r
			return resp, nil
		}),
	}
	return newClient(cfg, &Config{Endpoint: endpoint, BucketName: "bucket"})
}

func assertGCSSignature(t *testing.T, r *http.Request, signed []string, creds aws.CredentialsProvider) {
	t.Helper()
	// Check SDK signature consistency using only the declared headers. Unsigned
	// fields such as Accept-Encoding have no effect, regardless of their wire value.
	check := r.Clone(r.Context())
	for name := range check.Header {
		if !slices.Contains(signed, strings.ToLower(name)) {
			check.Header.Del(name)
		}
	}
	stamp, err := time.Parse("20060102T150405Z", check.Header.Get("X-Amz-Date"))
	assert.NoError(t, err)
	key, err := creds.Retrieve(r.Context())
	assert.NoError(t, err)
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	err = signer.SignHTTP(r.Context(), key, check, check.Header.Get("X-Amz-Content-Sha256"), "s3", "us-west1", stamp)
	assert.NoError(t, err)
	assert.Equal(t, r.Header.Get("Authorization"), check.Header.Get("Authorization"))
}

func TestMinIOUploadSigning(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		gcs      bool
	}{
		{gcsEndpoint, true},
		{"https://STORAGE.googleapis.com:443/", true},
		{"https://storage.googleapis.com:8443", false},
		{"https://minio.example.org", false},
		{"https://storage.googleapis.com.example.org", false},
		{"https://bucket.storage.googleapis.com", false},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			var methods []string
			client := signingClient(t, tc.endpoint, tc.gcs, func(r *http.Request, body []byte) *http.Response {
				methods = append(methods, r.Method)
				if r.Method == http.MethodPut {
					assert.Equal(t, "1970-01-01T00:00:01Z", r.Header.Get("X-Amz-Meta-Modification-Time"))
					switch {
					case tc.gcs:
						assert.Equal(t, "ok", string(body))
					case r.URL.Path == "/bucket/note":
						assert.Equal(t, "x-amz-checksum-sha256", r.Header.Get("X-Amz-Trailer"))
					default:
						assert.Equal(t, "x-amz-checksum-crc32", r.Header.Get("X-Amz-Trailer"))
					}
				}
				return uploadResponse(http.StatusOK, "")
			})
			mtime := time.Unix(1, 0).UTC()
			_, err := client.SendContent("note", []byte("ok"), mtime)
			require.NoError(t, err)
			require.NoError(t, client.Delete("note"))
			_, err = client.SendFile("file", strings.NewReader("ok"), "text/plain", mtime)
			require.NoError(t, err)
			assert.Equal(t, []string{"PUT", "HEAD", "DELETE", "PUT"}, methods)
		})
	}
}

func TestGCSEmptyUploads(t *testing.T) {
	var puts []string
	client := signingClient(t, gcsEndpoint, true, func(r *http.Request, body []byte) *http.Response {
		if r.Method == http.MethodPut {
			puts = append(puts, r.URL.Path)
			assert.Empty(t, body)
		}
		return uploadResponse(http.StatusOK, "")
	})
	_, err := client.SendContent("note", nil, time.Time{})
	require.NoError(t, err)
	_, err = client.SendFile("file", strings.NewReader(""), "text/plain", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []string{"/bucket/note", "/bucket/file"}, puts)
}

func TestGCSTransferManagerRetryNonSeekableFile(t *testing.T) {
	const key = "附件/空 格+1.txt"
	attempts := 0
	client := signingClient(t, gcsEndpoint, true, func(r *http.Request, body []byte) *http.Response {
		attempts++
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/bucket/"+key, r.URL.Path)
		assert.Equal(t, "retry body", string(body))
		if attempts == 1 {
			return uploadResponse(http.StatusServiceUnavailable, `<Error><Code>ServiceUnavailable</Code></Error>`)
		}
		return uploadResponse(http.StatusOK, "")
	})
	input := struct{ io.Reader }{strings.NewReader("retry body")}
	_, err := client.SendFile(key, input, "text/plain", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
}

func TestGCSGetObject(t *testing.T) {
	const content = "backup content"
	client := signingClient(t, gcsEndpoint, true, func(r *http.Request, _ []byte) *http.Response {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/bucket/file", r.URL.Path)
		resp := uploadResponse(http.StatusOK, content)
		resp.ContentLength = int64(len(content))
		return resp
	})
	out, err := client.S3Client.GetObject(t.Context(), &s3.GetObjectInput{
		Bucket: aws.String("bucket"), Key: aws.String("file"),
	})
	require.NoError(t, err)
	defer out.Body.Close()
	body, err := io.ReadAll(out.Body)
	require.NoError(t, err)
	assert.Equal(t, content, string(body))
}

func TestGCSPresignKeepsSDKHeaders(t *testing.T) {
	client := signingClient(t, gcsEndpoint, true, func(*http.Request, []byte) *http.Response {
		t.Error("presigning must not send a request")
		return uploadResponse(http.StatusBadRequest, "")
	})
	out, err := s3.NewPresignClient(client.S3Client).PresignPutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("bucket"), Key: aws.String("file"),
	})
	require.NoError(t, err)
	u, err := url.Parse(out.URL)
	require.NoError(t, err)
	assert.Equal(t, "/bucket/file", u.Path)
	assert.Equal(t, "host", u.Query().Get("X-Amz-SignedHeaders"))
	assert.NotEmpty(t, u.Query().Get("X-Amz-Signature"))
}

func TestGCSDirectPutObjectWithSeekableBody(t *testing.T) {
	client := signingClient(t, gcsEndpoint, true, func(r *http.Request, body []byte) *http.Response {
		assert.Equal(t, "direct", string(body))
		return uploadResponse(http.StatusOK, "")
	})
	_, err := client.S3Client.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("bucket"), Key: aws.String("file"), Body: strings.NewReader("direct"),
	})
	require.NoError(t, err)
}

func TestGCSMultipartUpload(t *testing.T) {
	for _, tc := range []struct {
		name string
		tail string
		fail bool
	}{
		{"full parts", "efgh", false},
		{"short last part", "ef", false},
		{"abort on failure", "ef", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var arrivals atomic.Int32
			both := make(chan struct{})
			var finalMethod string
			client := signingClient(t, gcsEndpoint, true, func(r *http.Request, body []byte) *http.Response {
				query := r.URL.Query()
				if query.Has("uploads") {
					assert.Equal(t, http.MethodPost, r.Method)
					return uploadResponse(http.StatusOK, `<InitiateMultipartUploadResult><UploadId>test</UploadId></InitiateMultipartUploadResult>`)
				}
				assert.Equal(t, "test", query.Get("uploadId"))
				if r.Method == http.MethodPut {
					// Require two in-flight parts, regardless of which worker gets here first.
					if arrivals.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-time.After(2 * time.Second):
						t.Error("second part never arrived")
					}

					number := query.Get("partNumber")
					switch number {
					case "1":
						assert.Equal(t, "abcd", string(body))
					case "2":
						assert.Equal(t, tc.tail, string(body))
						if tc.fail {
							return uploadResponse(http.StatusForbidden, `<Error><Code>AccessDenied</Code></Error>`)
						}
					default:
						t.Errorf("unexpected part number %q", number)
					}
					resp := uploadResponse(http.StatusOK, "")
					resp.Header.Set("ETag", "part-"+number)
					return resp
				}

				finalMethod = r.Method
				if r.Method == http.MethodDelete {
					return uploadResponse(http.StatusNoContent, "")
				}
				var completed struct {
					Numbers []int    `xml:"Part>PartNumber"`
					ETags   []string `xml:"Part>ETag"`
				}
				assert.NoError(t, xml.Unmarshal(body, &completed))
				assert.Equal(t, []int{1, 2}, completed.Numbers)
				assert.Equal(t, []string{"part-1", "part-2"}, completed.ETags)
				assert.NotContains(t, string(body), "Checksum")
				return uploadResponse(http.StatusOK, `<CompleteMultipartUploadResult/>`)
			})

			_, err := client.TransferManager.UploadObject(t.Context(), &transfermanager.UploadObjectInput{
				Bucket: aws.String("bucket"), Key: aws.String("file"), Body: strings.NewReader("abcd" + tc.tail),
			}, func(o *transfermanager.Options) {
				// Scale down the SDK's buffers and threshold, not the multipart protocol.
				o.PartSizeBytes = 4
				o.MultipartUploadThreshold = 4
				o.Concurrency = 2
			})
			assert.Equal(t, int32(2), arrivals.Load())
			if tc.fail {
				require.ErrorContains(t, err, "AccessDenied")
				assert.Equal(t, http.MethodDelete, finalMethod)
			} else {
				require.NoError(t, err)
				assert.Equal(t, http.MethodPost, finalMethod)
			}
		})
	}
}
