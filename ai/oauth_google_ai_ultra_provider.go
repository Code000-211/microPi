package ai

// µPi: registers the Google AI Ultra plan sign-in with the shared OAuth provider registry
// (ai.RegisterOAuthProvider), the list `/login`, `upi login` and the auth contribution discovery
// enumerate. The port only registered the plan's ModelsProvider, so the plan was reachable from the
// model runtime but not from any sign-in surface.

import (
	"context"
	"encoding/json"
	"errors"
)

// GoogleAIUltraOAuthProvider adapts the Google AI Ultra plan sign-in to OAuthProviderInterface.
type GoogleAIUltraOAuthProvider struct {
	Client GoogleAIUltraClient
}

func (p GoogleAIUltraOAuthProvider) ID() string                          { return string(KnownProviderGoogleAIUltra) }
func (p GoogleAIUltraOAuthProvider) Name() string                        { return "Google AI Ultra plan" }
func (p GoogleAIUltraOAuthProvider) IsSubscription() bool                { return true }
func (p GoogleAIUltraOAuthProvider) UsesCallbackServer() bool            { return true }
func (p GoogleAIUltraOAuthProvider) GetAPIKey(c OAuthCredentials) string { return c.Access }

// Login runs the Google AI Ultra plan sign-in without cancellation. Prefer LoginContext.
func (p GoogleAIUltraOAuthProvider) Login(callbacks OAuthLoginCallbacks) (OAuthCredentials, error) {
	return p.LoginContext(context.Background(), callbacks)
}

// LoginContext runs the Google AI Ultra plan sign-in with cancellation.
func (p GoogleAIUltraOAuthProvider) LoginContext(ctx context.Context, callbacks OAuthLoginCallbacks) (OAuthCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	credential, err := loginGoogleAIUltra(ctx, p.oauthClient(), googleAIUltraInteraction(callbacks))
	if err != nil {
		return OAuthCredentials{}, err
	}
	return googleAIUltraOAuthCredentials(credential)
}

// RefreshToken refreshes a stored Google AI Ultra plan credential without cancellation. Prefer RefreshTokenContext.
func (p GoogleAIUltraOAuthProvider) RefreshToken(creds OAuthCredentials) (OAuthCredentials, error) {
	return p.RefreshTokenContext(context.Background(), creds)
}

// RefreshTokenContext refreshes a stored Google AI Ultra plan credential with cancellation.
func (p GoogleAIUltraOAuthProvider) RefreshTokenContext(ctx context.Context, creds OAuthCredentials) (OAuthCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	credential, err := credentialFromOAuth(creds)
	if err != nil {
		return OAuthCredentials{}, err
	}
	refreshed, err := refreshGoogleAIUltra(ctx, p.oauthClient(), credential)
	if err != nil {
		return OAuthCredentials{}, err
	}
	return googleAIUltraOAuthCredentials(refreshed)
}

// oauthClient resolves the OAuth client when a flow runs, so a program that sets the client through
// the environment after start — and the registry's zero-value entry — use the same client.
func (p GoogleAIUltraOAuthProvider) oauthClient() GoogleAIUltraClient {
	if p.Client.ClientID != "" && p.Client.ClientSecret != "" {
		return p.Client
	}
	return DefaultGoogleAIUltraClient()
}

// googleAIUltraInteraction presents the plan's sign-in through OAuthLoginCallbacks.
func googleAIUltraInteraction(callbacks OAuthLoginCallbacks) AuthInteraction {
	return AuthInteraction{
		Notify: func(event AuthEvent) {
			switch value := event.(type) {
			case AuthURLEvent:
				if callbacks.OnAuth != nil {
					callbacks.OnAuth(OAuthAuthInfo{URL: value.URL, Instructions: value.Instructions})
				}
			case AuthInfoEvent:
				progress(callbacks, value.Message)
			case AuthProgressEvent:
				progress(callbacks, value.Message)
			}
		},
		Prompt: func(ctx context.Context, prompt AuthPrompt) (string, error) {
			manual, isManual := prompt.(AuthManualCodePrompt)
			if isManual {
				switch {
				case callbacks.OnManualCodePromptContext != nil:
					return callbacks.OnManualCodePromptContext(ctx, manual)
				case callbacks.OnManualCodeInputContext != nil:
					return callbacks.OnManualCodeInputContext(ctx)
				case callbacks.OnManualCodeInput != nil:
					return callbacks.OnManualCodeInput()
				}
			}
			message, placeholder := authPromptText(prompt)
			switch {
			case callbacks.OnPromptContext != nil:
				return callbacks.OnPromptContext(ctx, OAuthPrompt{Message: message, Placeholder: placeholder})
			case callbacks.OnPrompt != nil:
				return callbacks.OnPrompt(OAuthPrompt{Message: message, Placeholder: placeholder})
			}
			return "", errors.New("Google AI Ultra plan sign-in needs an interactive terminal")
		},
	}
}

func progress(callbacks OAuthLoginCallbacks, message string) {
	if callbacks.OnProgress != nil && message != "" {
		callbacks.OnProgress(message)
	}
}

// authPromptText reads the message and placeholder of a prompt the plan's flow built for a browser sign-in.
func authPromptText(prompt AuthPrompt) (string, string) {
	switch value := prompt.(type) {
	case AuthManualCodePrompt:
		return value.Message, value.Placeholder
	case AuthSecretPrompt:
		return value.Message, value.Placeholder
	case AuthTextPrompt:
		return value.Message, value.Placeholder
	default:
		return "Google AI Ultra plan sign-in", ""
	}
}

// googleAIUltraOAuthCredentials converts a stored credential into the registry's OAuth credential.
func googleAIUltraOAuthCredentials(credential Credential) (OAuthCredentials, error) {
	data, err := json.Marshal(credential)
	if err != nil {
		return OAuthCredentials{}, err
	}
	var credentials OAuthCredentials
	if err := json.Unmarshal(data, &credentials); err != nil {
		return OAuthCredentials{}, err
	}
	return credentials, nil
}
