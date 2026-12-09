package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"time"
)

var ErrEmailChangeDelivery = errors.New("could not send an email change code")

func (s *AuthService) emailChangeSessionKey(token string) string {
	mac := hmac.New(sha256.New, s.jwtSecret)
	_, _ = mac.Write([]byte("member-email-change\x00" + token))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *AuthService) RequestMemberEmailChange(
	ctx context.Context, userID, token, password, email, locale string,
) (bool, error) {
	if !s.email.IsConfigured() {
		return false, ErrEmailNotConfigured
	}
	challenge, err := s.users.StartMemberEmailChange(ctx, userID, password, email, s.emailChangeSessionKey(token))
	if err != nil {
		return false, err
	}

	requiresCurrentCode := challenge.CurrentEmail != ""
	if requiresCurrentCode {
		err = s.email.sendEmailChangeCode(ctx, challenge.CurrentEmail, challenge.CurrentCode, locale, true)
	}
	if err == nil {
		err = s.email.sendEmailChangeCode(ctx, email, challenge.NewCode, locale, false)
	}
	if err != nil {
		// Only discard this request. Another tab could have started a newer one
		// while Brevo was responding, and a disconnected browser can retry.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if cleanupErr := s.users.DiscardMemberEmailChange(cleanupCtx, userID, challenge.ID); cleanupErr != nil {
			slog.Error("failed to discard email change challenge", "userId", userID, "error", cleanupErr)
		}
		// A provider error can include the destination or message content.
		slog.Warn("email change code delivery failed", "userId", userID)
		return false, ErrEmailChangeDelivery
	}
	return requiresCurrentCode, nil
}

func (s *AuthService) ConfirmMemberEmailChange(ctx context.Context, userID, token, email, currentCode, newCode string) error {
	return s.users.ConfirmMemberEmailChange(ctx, userID, email, currentCode, newCode,
		s.emailChangeSessionKey(token), revocationTTLFor(s.jwtExpiry))
}

func (s *EmailService) sendEmailChangeCode(ctx context.Context, to, code, locale string, currentMailbox bool) error {
	locale = normalizeLocale(locale)
	title := "Confirm your new email address"
	instruction := "Enter this code in your signed-in Hasnahena Foundation profile to verify your new email address."
	safety := "This code expires in 10 minutes. If you did not request this change, ignore this email."
	codeLabel := "Code"
	if currentMailbox {
		title = "Confirm the change from your current email address"
		instruction = "Enter this code in your signed-in Hasnahena Foundation profile to authorise changing your current email address."
		safety = "This code expires in 10 minutes. If you did not request this change, keep the code private and contact the office."
	}
	if locale == "bn" {
		title = "আপনার নতুন ইমেইল ঠিকানা যাচাই করুন"
		instruction = "নতুন ইমেইল ঠিকানা যাচাই করতে হাসনাহেনা ফাউন্ডেশনের প্রোফাইলে সাইন ইন করে এই কোডটি লিখুন।"
		safety = "কোডটি ১০ মিনিটের জন্য কার্যকর। আপনি এই অনুরোধ না করে থাকলে ইমেইলটি উপেক্ষা করুন।"
		codeLabel = "কোড"
		if currentMailbox {
			title = "বর্তমান ইমেইল ঠিকানা পরিবর্তনের অনুমোদন দিন"
			instruction = "বর্তমান ইমেইল ঠিকানা পরিবর্তনের অনুমোদন দিতে হাসনাহেনা ফাউন্ডেশনের প্রোফাইলে সাইন ইন করে এই কোডটি লিখুন।"
			safety = "কোডটি ১০ মিনিটের জন্য কার্যকর। আপনি এই অনুরোধ না করে থাকলে কোডটি গোপন রাখুন এবং অফিসে যোগাযোগ করুন।"
		}
	}
	body := fmt.Sprintf("%s\n\n%s: %s\n\n%s", instruction, codeLabel, code, safety)
	bodyHTML := fmt.Sprintf("<p>%s</p><p><strong>%s: %s</strong></p><p>%s</p>",
		html.EscapeString(instruction), html.EscapeString(codeLabel), html.EscapeString(code), html.EscapeString(safety))
	return s.sendWithRetry(ctx, to, title+" | Hasnahena Foundation",
		s.renderOfficialEmailText(locale, title, body),
		s.renderOfficialEmailHTML(locale, title, title, bodyHTML))
}
