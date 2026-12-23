package llmauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

// The name Amazon Bedrock is signed for.
const bedrockService = "bedrock"

// A clock that differs from the service's by more than this is corrected.
const clockTolerance = 2 * time.Minute

// DateReader is an Authorizer that wants to know the service's time, as the
// Date header of its reply gives it.
type DateReader interface{ ReadDate(date string) }

// AWS says which AWS identity signs. Everything unset is the SDK's default
// chain: the environment, the shared config and credentials files (SSO and
// credential_process included), web identity, and the container's or machine's
// role.
type AWS struct {
	Region, Profile                            string
	AccessKeyID, SecretAccessKey, SessionToken string
	// A role to assume with that identity.
	RoleARN, ExternalID string
}

// SigV4 signs a request to Amazon Bedrock with AWS Signature Version 4.
type SigV4 struct {
	// Tests replace it.
	Now    func() time.Time
	aws    AWS
	client *http.Client

	lock  sync.Mutex
	creds aws.CredentialsProvider
	// What the service's clock is ahead of this one.
	offset time.Duration
	// When credentials were last dropped.
	dropped time.Time
}

// NewSigV4 signs as a says, asking for credentials with client. It reads and
// connects to nothing until the first request.
func NewSigV4(a AWS, client *http.Client) *SigV4 {
	return &SigV4{Now: time.Now, aws: a, client: client}
}

// Authorize signs req, whose body is body.
func (s *SigV4) Authorize(ctx context.Context, req *http.Request, body []byte) error {
	provider, err := s.provider(ctx)
	if err != nil {
		return awsError(err)
	}
	creds, err := provider.Retrieve(ctx)
	if err != nil {
		return awsError(err)
	}
	s.lock.Lock()
	at := s.Now().Add(s.offset)
	s.lock.Unlock()
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), bedrockService, s.aws.Region, at); err != nil {
		return errors.New("unable to sign the request for AWS")
	}
	return nil
}

// Invalidate drops the temporary credentials, so that the next request asks for
// new ones. As Cached does, it drops at most once in maxBackoff: a service that
// refuses every signature is not one to fetch credentials for on every call.
func (s *SigV4) Invalidate(http.Header) {
	s.lock.Lock()
	defer s.lock.Unlock()
	cache, ok := s.creds.(interface{ Invalidate() })
	if ok && !s.Now().Before(s.dropped.Add(maxBackoff)) {
		cache.Invalidate()
		s.dropped = s.Now()
	}
}

// ReadDate corrects for a clock that is off, which AWS refuses signatures for.
func (s *SigV4) ReadDate(date string) {
	at, err := http.ParseTime(date)
	if err != nil {
		return
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	s.offset = at.Sub(s.Now())
	if s.offset.Abs() <= clockTolerance {
		s.offset = 0
	}
}

// provider is loaded once. A failure is not kept, so that a profile that is put
// right is used.
func (s *SigV4) provider(ctx context.Context) (aws.CredentialsProvider, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.creds != nil {
		return s.creds, nil
	}
	options := []func(*config.LoadOptions) error{config.WithRegion(s.aws.Region), config.WithHTTPClient(s.client)}
	if s.aws.Profile != "" {
		options = append(options, config.WithSharedConfigProfile(s.aws.Profile))
	}
	if s.aws.AccessKeyID != "" {
		options = append(options, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(s.aws.AccessKeyID, s.aws.SecretAccessKey, s.aws.SessionToken)))
	}
	loaded, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, err
	}
	creds := loaded.Credentials
	if s.aws.RoleARN != "" {
		creds = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(sts.NewFromConfig(loaded), s.aws.RoleARN,
			func(o *stscreds.AssumeRoleOptions) {
				o.RoleSessionName = "better-acars-processor"
				if s.aws.ExternalID != "" {
					o.ExternalID = &s.aws.ExternalID
				}
			}))
	}
	if creds == nil {
		return nil, errors.New("no credentials")
	}
	s.creds = creds
	return creds, nil
}

// awsError says what to check without the SDK's words, which can hold paths,
// account numbers and a credential process's output.
func awsError(err error) error {
	var (
		sso     *ssocreds.InvalidTokenError
		api     smithy.APIError
		profile config.SharedConfigProfileNotExistError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fmt.Errorf("no AWS credentials in time: %w", context.DeadlineExceeded)
	case errors.As(err, &sso):
		return errors.New("the AWS SSO sign-in has run out or was never made: run aws sso login")
	case errors.As(err, &api):
		return fmt.Errorf("AWS refused to give credentials: %s", api.ErrorCode())
	case errors.As(err, &profile):
		return errors.New("the AWS profile is not in the shared config files")
	}
	return errors.New("no usable AWS credentials: check AWS in the settings, the environment, the profile or the machine's role")
}
