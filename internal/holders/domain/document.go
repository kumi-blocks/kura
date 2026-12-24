package domain

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"
)

const (
	cpfLength  = 11
	cnpjLength = 14
	maskKeep   = 2
)

var (
	errDocumentLength = errors.New("must have 11 digits for individual or 14 characters for company")
	errDocumentChars  = errors.New("has characters that are not allowed")
	errDocumentDigits = errors.New("has invalid check digits")
)

var (
	cnpjFirstWeights  = []int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	cnpjSecondWeights = []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
)

// Document is a CPF or CNPJ without punctuation. It prints masked, so it never reaches a log or
// an error message by accident; Number gives the full value to whoever must store or return it.
type Document struct {
	number string
}

func ParseDocument(raw string, holderType HolderType) (Document, error) {
	number := normalizeDocument(raw)
	var err error
	switch holderType {
	case HolderTypeIndividual:
		err = checkCPF(number)
	case HolderTypeCompany:
		err = checkCNPJ(number)
	default:
		err = errDocumentLength
	}
	if err != nil {
		return Document{}, err
	}
	return Document{number: number}, nil
}

func RestoreDocument(number string) Document {
	return Document{number: number}
}

func (d Document) Number() string {
	return d.number
}

func (d Document) Masked() string {
	if len(d.number) <= maskKeep {
		return strings.Repeat("*", len(d.number))
	}
	return strings.Repeat("*", len(d.number)-maskKeep) + d.number[len(d.number)-maskKeep:]
}

func (d Document) String() string {
	return d.Masked()
}

func (d Document) GoString() string {
	return d.Masked()
}

func (d Document) LogValue() slog.Value {
	return slog.StringValue(d.Masked())
}

func normalizeDocument(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		switch r {
		case '.', '-', '/', ' ':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func checkCPF(number string) error {
	if len(number) != cpfLength {
		return errDocumentLength
	}
	for _, r := range number {
		if !isDigit(r) {
			return errDocumentChars
		}
	}
	if isRepeated(number) {
		return errDocumentDigits
	}
	first := computeCPFDigit(number[:9], 10)
	second := computeCPFDigit(number[:9]+strconv.Itoa(first), 11)
	if int(number[9]-'0') != first || int(number[10]-'0') != second {
		return errDocumentDigits
	}
	return nil
}

func computeCPFDigit(base string, firstWeight int) int {
	sum := 0
	for i, r := range base {
		sum += int(r-'0') * (firstWeight - i)
	}
	return sum * 10 % 11 % 10
}

func checkCNPJ(number string) error {
	if len(number) != cnpjLength {
		return errDocumentLength
	}
	for i, r := range number {
		if !isDigit(r) && (i >= 12 || r < 'A' || r > 'Z') {
			return errDocumentChars
		}
	}
	if isRepeated(number) {
		return errDocumentDigits
	}
	first := computeCNPJDigit(number[:12], cnpjFirstWeights)
	second := computeCNPJDigit(number[:12]+strconv.Itoa(first), cnpjSecondWeights)
	if int(number[12]-'0') != first || int(number[13]-'0') != second {
		return errDocumentDigits
	}
	return nil
}

func computeCNPJDigit(base string, weights []int) int {
	sum := 0
	for i, r := range base {
		sum += int(r-'0') * weights[i]
	}
	if rest := sum % 11; rest >= 2 {
		return 11 - rest
	}
	return 0
}

func isDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func isRepeated(number string) bool {
	return strings.Count(number, number[:1]) == len(number)
}
