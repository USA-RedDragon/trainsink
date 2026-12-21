package config

import (
	"errors"
	"strings"
)

// UploadsDriver names an upload storage backend.
type UploadsDriver string

const (
	UploadsDriverFilesystem UploadsDriver = "filesystem"
	UploadsDriverS3         UploadsDriver = "s3"
)

// Uploads selects the upload destination and object size limit.
type Uploads struct {
	Driver            UploadsDriver     `name:"driver" default:"filesystem" description:"Upload storage driver (filesystem or s3)"`
	FilesystemOptions FilesystemOptions `name:"filesystem"`
	S3Options         S3Options         `name:"s3"`
	MaxBytes          int64             `name:"max-bytes" default:"10737418240" description:"Maximum bytes per upload"`
}

// FilesystemOptions selects a local directory for uploads.
type FilesystemOptions struct {
	Directory string `name:"directory" default:"uploads" description:"Directory for uploaded files"`
}

// S3Options configures an S3-compatible bucket.
type S3Options struct {
	Endpoint    string `name:"endpoint" description:"Optional S3 endpoint URL"`
	Region      string `name:"region" default:"us-east-1" description:"S3 signing region"`
	Bucket      string `name:"bucket" description:"S3 bucket for uploads"`
	PathStyle   bool   `name:"path-style" default:"false" description:"Use path-style S3 addressing"`
	AccessKey   string `name:"access-key" secret:"true" description:"Optional static S3 access key ID"`
	SecretKey   string `name:"secret-key" secret:"true" description:"Optional static S3 secret access key"`
	PartSize    int64  `name:"part-size" default:"16777216" description:"S3 multipart upload part size in bytes (5 MiB to 5 GiB)"`
	Concurrency int    `name:"concurrency" default:"1" description:"Maximum part buffers per S3 upload (1 to 32, 1 for serial uploads)"`
}

func (u Uploads) validate() error {
	if u.MaxBytes <= 0 {
		return errors.New("upload size limit must be positive")
	}
	switch u.Driver {
	case UploadsDriverFilesystem:
		if strings.TrimSpace(u.FilesystemOptions.Directory) == "" {
			return errors.New("empty uploads directory")
		}
	case UploadsDriverS3:
		s := u.S3Options
		if strings.TrimSpace(s.Bucket) == "" || strings.TrimSpace(s.Region) == "" {
			return errors.New("S3 bucket and region required")
		}
		if (s.AccessKey == "") != (s.SecretKey == "") {
			return errors.New("S3 access key and secret key must be set together")
		}
		if s.Concurrency < 1 || s.Concurrency > 32 {
			return errors.New("S3 concurrency must be between 1 and 32")
		}
		if s.PartSize < 5<<20 || s.PartSize > 5<<30 {
			return errors.New("S3 part size must be between 5 MiB and 5 GiB")
		}
		if u.MaxBytes > 10000*s.PartSize {
			return errors.New("S3 upload limit exceeds 10000 parts")
		}
	default:
		return errors.New("unknown uploads driver")
	}
	return nil
}
