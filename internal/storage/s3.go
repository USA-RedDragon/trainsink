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
	"sync"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type s3Storage struct {
	spare         spares
	client        *s3.Client
	bucket        string
	max, partSize int64
	concurrency   int
}

func newS3(ctx context.Context, c config.Uploads) (Storage, error) {
	opts := c.S3Options
	if opts.PartSize == 0 {
		opts.PartSize = defaultPartSize
	}
	if opts.PartSize < 5<<20 || opts.PartSize > 5<<30 || opts.PartSize > math.MaxInt {
		return nil, errors.New("invalid S3 part size")
	}
	if opts.Concurrency == 0 {
		opts.Concurrency = 1
	}
	if opts.Concurrency < 1 || opts.Concurrency > 32 {
		return nil, errors.New("invalid S3 concurrency")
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
	return s3Storage{spare: make(spares, 1), client: client, bucket: opts.Bucket, max: c.MaxBytes, partSize: opts.PartSize, concurrency: opts.Concurrency}, nil
}

func (s s3Storage) URI(key string) string {
	return (&url.URL{Scheme: "s3", Host: s.bucket, Path: "/" + key}).String()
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
	obj, parts, err := s.uploadParts(ctx, key, upload.UploadId, body, expectedHex)
	if err != nil {
		return Object{}, err
	}
	obj.URI = s.URI(key)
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

func (s s3Storage) uploadParts(ctx context.Context, key string, id *string, body io.Reader, expected string) (Object, []types.CompletedPart, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	free := make(chan []byte, s.concurrency)
	for range s.concurrency {
		free <- nil
	}
	var borrowed [][]byte
	acquire := func(size int64) []byte {
		select {
		case <-ctx.Done():
			return nil
		case buf := <-free:
			if buf == nil {
				buf = s.spare.get(size)
				borrowed = append(borrowed, buf)
			}
			return buf[:size]
		}
	}
	type result struct {
		number int32
		tag    string
	}
	type job struct {
		data []byte
		part *result
	}
	jobs := make(chan job)
	var workers sync.WaitGroup
	for range s.concurrency {
		workers.Go(func() {
			for j := range jobs {
				tag, err := s.uploadPart(ctx, &key, id, &j.part.number, j.data)
				if err != nil {
					cancel(err)
				} else {
					j.part.tag = *tag
				}
				free <- j.data
			}
		})
	}
	var parts []types.CompletedPart
	var slots []result
	var count int32
	obj, err := transferParts(ctx, body, s.max, s.partSize, expected, acquire, func(data []byte) error {
		if count >= 10000 {
			return ErrTooLarge
		}
		// Workers need stable addresses even when the completion list grows.
		if len(slots) == 0 {
			slots = make([]result, 64)
		}
		part := &slots[0]
		slots = slots[1:]
		count++
		part.number = count
		parts = append(parts, types.CompletedPart{PartNumber: &part.number, ETag: &part.tag})
		select {
		case jobs <- job{data, part}:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	})
	close(jobs)
	if err != nil {
		cancel(err)
	}
	workers.Wait()
	for _, buf := range borrowed {
		s.spare.put(buf)
	}
	return obj, parts, context.Cause(ctx)
}

func (s s3Storage) uploadPart(ctx context.Context, key, id *string, number *int32, data []byte) (*string, error) {
	part, err := s.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: &s.bucket, Key: key, UploadId: id, PartNumber: number, Body: bytes.NewReader(data),
	})
	if err != nil {
		return nil, err
	}
	if aws.ToString(part.ETag) == "" {
		return nil, errors.New("S3 returned no part ETag")
	}
	return part.ETag, nil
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
