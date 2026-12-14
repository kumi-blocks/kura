package domain

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestParseDocumentAcceptsValidDocumentsAndNormalizesThem(t *testing.T) {
	cases := []struct {
		raw        string
		holderType HolderType
		want       string
	}{
		{"529.982.247-25", HolderTypeIndividual, "52998224725"},
		{"52998224725", HolderTypeIndividual, "52998224725"},
		{"11.222.333/0001-81", HolderTypeCompany, "11222333000181"},
		{"12.ABC.345/01DE-35", HolderTypeCompany, "12ABC34501DE35"},
		{"12.abc.345/01de-35", HolderTypeCompany, "12ABC34501DE35"},
	}
	for _, tc := range cases {
		document, err := ParseDocument(tc.raw, tc.holderType)
		if err != nil || document.Number() != tc.want {
			t.Errorf("%s %s: number = %q, err = %v", tc.holderType, tc.want, document.Number(), err)
		}
	}
}

func TestParseDocumentRejectsInvalidDocuments(t *testing.T) {
	cases := map[string]struct {
		raw        string
		holderType HolderType
		want       error
	}{
		"cpf check digit":       {"529.982.247-24", HolderTypeIndividual, errDocumentDigits},
		"cpf repeated digits":   {"111.111.111-11", HolderTypeIndividual, errDocumentDigits},
		"cpf too short":         {"5299822472", HolderTypeIndividual, errDocumentLength},
		"cpf with letters":      {"5299822472A", HolderTypeIndividual, errDocumentChars},
		"cnpj as individual":    {"11222333000181", HolderTypeIndividual, errDocumentLength},
		"cpf as company":        {"52998224725", HolderTypeCompany, errDocumentLength},
		"cnpj check digit":      {"11.222.333/0001-82", HolderTypeCompany, errDocumentDigits},
		"cnpj alfa check digit": {"12.ABC.345/01DE-36", HolderTypeCompany, errDocumentDigits},
		"cnpj letter in digits": {"12ABC34501DE3A", HolderTypeCompany, errDocumentChars},
		"cnpj repeated":         {"00000000000000", HolderTypeCompany, errDocumentDigits},
		"cnpj with symbol":      {"12ABC34501D#35", HolderTypeCompany, errDocumentChars},
		"unknown type":          {"52998224725", HolderType("trust"), errDocumentLength},
		"empty":                 {"", HolderTypeIndividual, errDocumentLength},
	}
	for label, tc := range cases {
		_, err := ParseDocument(tc.raw, tc.holderType)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", label, err, tc.want)
		}
		if tc.raw != "" && strings.Contains(err.Error(), normalizeDocument(tc.raw)) {
			t.Errorf("%s: the error repeats the document", label)
		}
	}
}

func TestDocumentNeverPrintsInFull(t *testing.T) {
	document := RestoreDocument("52998224725")
	holder := Holder{Name: "Maria", Document: document}
	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("holder", "document", document)
	outputs := map[string]string{
		"%v":   fmt.Sprintf("%v", document),
		"%#v":  fmt.Sprintf("%#v", document),
		"%+v":  fmt.Sprintf("%+v", holder),
		"slog": logged.String(),
	}
	for verb, output := range outputs {
		if strings.Contains(output, "52998224725") || strings.Contains(output, "529982247") {
			t.Errorf("%s prints the document: %s", verb, output)
		}
	}
	if document.Masked() != "*********25" {
		t.Errorf("masked = %q", document.Masked())
	}
	if RestoreDocument("1").Masked() != "*" {
		t.Errorf("short document is not fully masked")
	}
}
