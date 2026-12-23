package llmauth

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/logging"
)

// The name Amazon Bedrock is signed for.
const bedrockService = "bedrock"

// A clock that differs from the service's by more than this is corrected.
const clockTolerance = 2 * time.Minute

// The longest a fetch of credentials goes on, past what the SDK allows a
// credential_process.
const awsFetchLimit = 2 * time.Minute

// DateReader is an Authorizer that wants to know the service's time, as the
// Date header of its reply gives it.
type DateReader interface{ ReadDate(date string) }

// AWS says which AWS identity signs. Everything unset is the SDK's default
// chain: the environment, the shared config and credentials files (SSO and
// credential_process included), web identity, and the container's or machine's
// role.
type AWS struct {
	Region, Profile string
	// The name requests are signed for, bedrock when unset.
	Service                                    string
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

	lock sync.Mutex
	// What was loaded from the settings, the environment and the files, nil
	// until the next request loads it.
	creds *loaded
	// What the service's clock is ahead of this one.
	offset time.Duration
	// When credentials were last dropped.
	dropped time.Time
}

// A provider is held by pointer, so that one can be told from another.
type loaded struct{ provider aws.CredentialsProvider }

// NewSigV4 signs as a says, asking for credentials with client. It reads and
// connects to nothing until the first request.
func NewSigV4(a AWS, client *http.Client) *SigV4 {
	return &SigV4{Now: time.Now, aws: a, client: client}
}

// Authorize signs req, whose body is body.
func (s *SigV4) Authorize(ctx context.Context, req *http.Request, body []byte) error {
	current, err := s.load(ctx)
	if err != nil {
		return awsError(err)
	}
	creds, err := s.retrieve(ctx, current)
	if err != nil {
		return awsError(err)
	}
	s.lock.Lock()
	at := s.Now().Add(s.offset)
	s.lock.Unlock()
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), cmp.Or(s.aws.Service, bedrockService), s.aws.Region, at); err != nil {
		return errors.New("unable to sign the request for AWS")
	}
	return nil
}

// retrieve waits for credentials no longer than ctx allows. A fetch that is
// only late goes on, and the next request gets it. One that fails, however late,
// drops what was loaded, so that the files are read again.
func (s *SigV4) retrieve(ctx context.Context, current *loaded) (aws.Credentials, error) {
	var (
		creds aws.Credentials
		err   error
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		fetch, cancel := context.WithTimeout(context.WithoutCancel(ctx), awsFetchLimit)
		defer cancel()
		if creds, err = current.provider.Retrieve(fetch); err != nil {
			s.lock.Lock()
			defer s.lock.Unlock()
			if s.creds == current {
				s.creds = nil
			}
		}
	}()
	select {
	case <-done:
		return creds, err
	case <-ctx.Done():
		return aws.Credentials{}, ctx.Err()
	}
}

// Invalidate drops what was loaded, so that the next request reads the files
// again and asks for new credentials. As Cached does, it drops at most once in
// maxBackoff: a service that refuses every signature is not one to fetch
// credentials for on every call.
func (s *SigV4) Invalidate(http.Header) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.creds != nil && !s.Now().Before(s.dropped.Add(maxBackoff)) {
		s.creds = nil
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

// LoadProfile reads a profile from the shared config and credentials files and
// nothing else. No name means AWS_PROFILE, or the default profile.
func LoadProfile(ctx context.Context, name string) (config.SharedConfig, error) {
	env, err := config.NewEnvConfig()
	if err != nil {
		return config.SharedConfig{}, err
	}
	return config.LoadSharedConfigProfile(ctx, cmp.Or(name, env.SharedConfigProfile, "default"),
		func(o *config.LoadSharedConfigOptions) {
			if env.SharedConfigFile != "" {
				o.ConfigFiles = []string{env.SharedConfigFile}
			}
			if env.SharedCredentialsFile != "" {
				o.CredentialsFiles = []string{env.SharedCredentialsFile}
			}
			o.Logger = logging.Nop{}
		})
}

// otherProfile tells whether a profile was chosen that does not ask for the
// machine's own role, which the SDK would fall back to if the profile gave no
// credentials.
func (s *SigV4) otherProfile(ctx context.Context) bool {
	name := cmp.Or(s.aws.Profile, os.Getenv("AWS_PROFILE"), os.Getenv("AWS_DEFAULT_PROFILE"))
	if name == "" {
		return false
	}
	profile, err := LoadProfile(ctx, name)
	if err != nil {
		// A name that is not there, such as one mistyped in
		// AWS_DEFAULT_PROFILE, is still a choice.
		return true
	}
	source := &profile
	for source.Source != nil {
		source = source.Source
	}
	return source.CredentialSource != "Ec2InstanceMetadata"
}

func (s *SigV4) loadOptions(ctx context.Context) []func(*config.LoadOptions) error {
	options := []func(*config.LoadOptions) error{
		config.WithRegion(s.aws.Region), config.WithHTTPClient(s.client),
		// The SDK writes to stderr, and its words can name accounts and roles.
		config.WithLogger(logging.Nop{}),
	}
	if s.aws.Profile != "" {
		options = append(options, config.WithSharedConfigProfile(s.aws.Profile))
	}
	if s.aws.AccessKeyID != "" {
		options = append(options, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(s.aws.AccessKeyID, s.aws.SecretAccessKey, s.aws.SessionToken)))
	}
	if s.otherProfile(ctx) {
		options = append(options, config.WithEC2IMDSClientEnableState(imds.ClientDisabled))
	}
	return options
}

// load is kept until a request fails to get credentials or has them refused.
func (s *SigV4) load(ctx context.Context) (*loaded, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.creds != nil {
		return s.creds, nil
	}
	cfg, err := config.LoadDefaultConfig(ctx, s.loadOptions(ctx)...)
	if err != nil {
		return nil, err
	}
	creds := cfg.Credentials
	if s.aws.RoleARN != "" {
		creds = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), s.aws.RoleARN,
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
	s.creds = &loaded{creds}
	return s.creds, nil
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
