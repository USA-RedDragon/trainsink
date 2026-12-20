package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type s3Storage struct {
	client        *s3.Client
	bucket        string
	max, partSize int64
}

func newS3(ctx context.Context, c config.Uploads) (Storage, error) {
	opts := c.S3Options
	if opts.PartSize == 0 {
		opts.PartSize = 16 << 20
	}
	if opts.PartSize < 5<<20 || opts.PartSize > 5<<30 || opts.PartSize > math.MaxInt {
		return nil, errors.New("invalid S3 part size")
	}
	load := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(opts.Region)}
	if (opts.AccessKey == "") != (opts.SecretKey == "") {
		return nil, errors.New("incomplete S3 credentials")
	}
	if opts.AccessKey != "" {
		load = append(load, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(opts.AccessKey, opts.SecretKey, "")))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, load...)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = opts.PathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		if opts.Endpoint != "" {
			o.BaseEndpoint = aws.String(opts.Endpoint)
		}
	})
	return s3Storage{client: client, bucket: opts.Bucket, max: c.MaxBytes, partSize: opts.PartSize}, nil
}

func (s s3Storage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if !validKey(key) {
		return nil, fs.ErrInvalid
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if status(err) == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s s3Storage) Put(ctx context.Context, key string, body io.Reader, expectedHex string) (result Object, retErr error) {
	if !validKey(key) {
		return Object{}, fs.ErrInvalid
	}
	upload, err := s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return Object{}, err
	}
	if aws.ToString(upload.UploadId) == "" {
		return Object{}, errors.New("S3 returned no upload ID")
	}
	complete := false
	defer func() {
		if complete {
			return
		}
		// A disconnected HTTP client must not cancel cleanup of uploaded parts.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, abortErr := s.client.AbortMultipartUpload(cleanup, &s3.AbortMultipartUploadInput{Bucket: &s.bucket, Key: &key, UploadId: upload.UploadId})
		if abortErr != nil && status(abortErr) != http.StatusNotFound {
			retErr = errors.Join(retErr, abortErr)
		}
	}()
	var parts []types.CompletedPart
	var number int32
	obj, err := transfer(ctx, body, s.max, s.partSize, expectedHex, func(data []byte) error {
		if number >= 10000 {
			return ErrTooLarge
		}
		number++
		part, err := s.client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: &s.bucket, Key: &key, UploadId: upload.UploadId,
			PartNumber: aws.Int32(number), Body: bytes.NewReader(data),
		})
		if err != nil {
			return err
		}
		if aws.ToString(part.ETag) == "" {
			return errors.New("S3 returned no part ETag")
		}
		parts = append(parts, types.CompletedPart{PartNumber: aws.Int32(number), ETag: part.ETag})
		return nil
	})
	if err != nil {
		return Object{}, err
	}
	obj.URI = (&url.URL{Scheme: "s3", Host: s.bucket, Path: "/" + key}).String()
	_, err = s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &s.bucket, Key: &key, UploadId: upload.UploadId, IfNoneMatch: aws.String("*"),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	switch status(err) {
	case http.StatusConflict, http.StatusPreconditionFailed:
		return compare(ctx, s, key, obj)
	}
	if err != nil {
		return Object{}, err
	}
	complete = true
	return obj, nil
}

func status(err error) int {
	type responseError interface {
		error
		HTTPStatusCode() int
	}
	if response, ok := errors.AsType[responseError](err); ok {
		return response.HTTPStatusCode()
	}
	return 0
}
