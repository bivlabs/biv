package tools

import (
	"errors"
	"regexp"
)

var ErrSubscriptionPurchase = errors.New("subscription purchase is not available")

const SpendLimitRaise = "spend_limit_raise"

const ConversationDelete = "conversation_delete"

const PicturesSend = "pictures_send"

func OwnerOnly(class string) bool {
	return class == SpendLimitRaise || class == ConversationDelete || class == PicturesSend
}

var paymentLabel = regexp.MustCompile(`(?i)\b(pay|payment|buy|purchase|order|checkout|subscribe|upgrade)\b|결제|구매|지불|주문|구독|업그레이드`)

func PaymentControl(label string) bool { return paymentLabel.MatchString(label) }
