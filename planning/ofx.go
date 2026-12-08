package planning

import (
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// These issuer codes report a posted financing charge against the card.
func cardFinanceCharge(kind string) bool {
	return kind == "INT" || kind == "FEE" || kind == "SRVCHG"
}

type bankTransaction struct {
	review               *CSVReferenceReview
	line                 int
	id, date, name, kind string
	target, action       string
	amount               USD
}
type depositStatement struct {
	bank, account string
	creditCard    bool
	csvPreset     string
	csvMapping    *BankCSVMapping
	rows          []bankTransaction
	closing       *DatedCash
}
type ofxNode struct {
	XMLName  xml.Name
	Text     string    `xml:",chardata"`
	Children []ofxNode `xml:",any"`
}

func (n ofxNode) nodes(name string) []ofxNode {
	var found []ofxNode
	for _, child := range n.Children {
		if child.XMLName.Local == name {
			found = append(found, child)
		}
	}
	return found
}
func (n ofxNode) one(name string) (ofxNode, error) {
	found := n.nodes(name)
	if len(found) != 1 {
		return ofxNode{}, fmt.Errorf("expected one %s inside %s", name, n.XMLName.Local)
	}
	return found[0], nil
}
func (n ofxNode) value(name string) (string, error) {
	child, err := n.one(name)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(child.Text)
	if value == "" || len(child.Children) > 0 {
		return "", fmt.Errorf("invalid %s", name)
	}
	return value, nil
}

// OFX 1.x permits a leaf's end tag to be omitted. Aggregates still require
// matching end tags, checked by the XML decoder after this normalization.
var sgmlLeaf = regexp.MustCompile(`<([A-Z0-9_.]+)>([^<]+)`)

func closeLeaves(input string) string {
	var out strings.Builder
	last := 0
	for _, m := range sgmlLeaf.FindAllStringSubmatchIndex(input, -1) {
		out.WriteString(input[last:m[1]])
		name := input[m[2]:m[3]]
		if strings.TrimSpace(input[m[4]:m[5]]) != "" && !strings.HasPrefix(input[m[1]:], "</"+name+">") {
			out.WriteString("</" + name + ">")
		}
		last = m[1]
	}
	out.WriteString(input[last:])
	return out.String()
}

var postedDate = regexp.MustCompile(`^([0-9]{8})([0-9]{6}(\.[0-9]+)?(\[[-+0-9.:A-Za-z]+\])?)?$`)

func statementDate(raw string) (string, error) {
	m := postedDate.FindStringSubmatch(raw)
	if m == nil {
		return "", errors.New("invalid OFX local date")
	}
	day, err := time.Parse("20060102", m[1])
	if err != nil || day.Year() < 1900 || day.Year() > 2199 {
		return "", errors.New("invalid OFX local date")
	}
	if len(raw) >= 14 {
		if _, err = time.Parse("150405", raw[8:14]); err != nil {
			return "", err
		}
	}
	return day.Format(time.DateOnly), nil
}

func parseStatement(input string) (depositStatement, error) {
	var out depositStatement
	if len(input) > 4<<20 {
		return out, errors.New("statement exceeds 4 MiB")
	}
	start := strings.Index(input, "<OFX>")
	if start < 0 {
		return out, errors.New("missing OFX document; for a CSV bank export supply csvMapping on the statement request")
	}
	header, body := strings.TrimSpace(input[:start]), strings.TrimSpace(input[start:])
	switch {
	case strings.HasPrefix(header, "OFXHEADER:100"):
		body = closeLeaves(body)
	case header == "", strings.HasPrefix(header, "<?xml"), strings.HasPrefix(header, "<?OFX"):
	default:
		return out, errors.New("unsupported OFX header")
	}
	var root ofxNode
	decoder := xml.NewDecoder(strings.NewReader(body))
	if err := decoder.Decode(&root); err != nil {
		return out, err
	}
	if strings.TrimSpace(body[decoder.InputOffset():]) != "" {
		return out, errors.New("unexpected content after OFX")
	}
	if root.XMLName.Local != "OFX" {
		return out, errors.New("expected OFX")
	}
	path := []string{"BANKMSGSRSV1", "STMTTRNRS", "STMTRS"}
	accountTag := "BANKACCTFROM"
	if len(root.nodes("CREDITCARDMSGSRSV1")) > 0 {
		out.creditCard = true
		path = []string{"CREDITCARDMSGSRSV1", "CCSTMTTRNRS", "CCSTMTRS"}
		accountTag = "CCACCTFROM"
	}
	for _, n := range root.Children {
		if n.XMLName.Local != path[0] && n.XMLName.Local != "SIGNONMSGSRSV1" {
			return out, errors.New("only a single bank statement is supported")
		}
	}
	statement := root
	for _, name := range path {
		var err error
		statement, err = statement.one(name)
		if err != nil {
			return out, err
		}
	}
	currency, err := statement.value("CURDEF")
	if err != nil || currency != "USD" {
		return out, errors.New("provide a USD bank statement")
	}
	account, err := statement.one(accountTag)
	if err != nil {
		return out, err
	}
	if !out.creditCard {
		out.bank, err = account.value("BANKID")
		if err != nil {
			return out, err
		}
		kind, err := account.value("ACCTTYPE")
		if err != nil || (kind != "CHECKING" && kind != "SAVINGS") {
			return out, errors.New("expected CHECKING or SAVINGS")
		}
	}
	out.account, err = account.value("ACCTID")
	if err != nil {
		return out, err
	}

	if len(statement.nodes("LEDGERBAL")) > 0 {
		bal, err := statement.one("LEDGERBAL")
		if err != nil {
			return out, err
		}
		value, err := bal.value("BALAMT")
		if err != nil {
			return out, err
		}
		amount, err := ParseUSD(value)
		if err != nil {
			return out, err
		}
		raw, err := bal.value("DTASOF")
		if err != nil {
			return out, err
		}
		day, err := statementDate(raw)
		if err != nil {
			return out, err
		}
		out.closing = &DatedCash{Date: day, Amount: amount}
	}
	list, err := statement.one("BANKTRANLIST")
	if err != nil {
		return out, err
	}
	for _, n := range list.nodes("STMTTRN") {
		var target, action string
		if len(n.nodes("CORRECTFITID"))+len(n.nodes("CORRECTACTION")) > 0 {
			target, err = n.value("CORRECTFITID")
			if err != nil {
				return out, err
			}
			action, err = n.value("CORRECTACTION")
			if err != nil || (action != "REPLACE" && action != "DELETE") {
				return out, errors.New("bank correction needs CORRECTACTION REPLACE or DELETE")
			}
		}
		id, err := n.value("FITID")
		if err != nil {
			return out, err
		}
		name, err := n.value("NAME")
		if err != nil && !(action == "DELETE" && len(n.nodes("NAME")) == 0) {
			return out, err
		}
		if len(name) > 160 {
			return out, errors.New("payee exceeds 160 bytes")
		}
		raw, err := n.value("TRNAMT")
		if err != nil {
			return out, err
		}
		amount, err := ParseUSD(strings.TrimPrefix(raw, "+"))
		if err != nil || amount.cents == 0 && action != "DELETE" || amount.cents > 10000000000 || amount.cents < -10000000000 {
			return out, errors.New("posted amount must be nonzero USD within the supported Budget range")
		}
		stamp, err := n.value("DTPOSTED")
		if err != nil {
			return out, err
		}
		date, err := statementDate(stamp)
		if err != nil {
			return out, err
		}
		kind, err := n.value("TRNTYPE")
		if err != nil {
			return out, err
		}
		debit := kind == "DEBIT" || out.creditCard && (kind == "POS" || cardFinanceCharge(kind)) || !out.creditCard && kind == "PAYMENT"
		credit := kind == "CREDIT" || out.creditCard && kind == "PAYMENT"
		if !(action == "DELETE" || kind == "XFER" || credit && amount.cents > 0 || debit && amount.cents < 0) {
			return out, errors.New("provide a signed DEBIT or CREDIT, a checking PAYMENT debit, a confirmed owned-account XFER, or a card POS/INT/FEE/SRVCHG debit or PAYMENT credit")
		}
		out.rows = append(out.rows, bankTransaction{id: id, date: date, name: name, kind: kind, amount: amount, target: target, action: action})
	}
	if len(out.rows) == 0 {
		return out, errors.New("provide at least one posted transaction")
	}
	return out, nil
}
