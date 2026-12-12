package planning

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	ofxMaxBytes        = 4 << 20 // 4 MiB
	ofxMaxXMLDepth     = 32
	ofxMaxXMLNodes     = 200000
	ofxMaxTransactions = 10000
	ofxMaxPositions    = 10000
	ofxMaxSecurities   = 10000
)

// BrokeragePositionReconciliation compares an aggregate OFX INVPOSLIST position
// against post-import tracked lot totals for one symbol without fabricating
// synthetic per-lot acquisition dates or cost basis.
type BrokeragePositionReconciliation struct {
	Symbol                string         `json:"symbol"`
	UniqueID              string         `json:"uniqueId,omitempty"`
	PriceAsOf             string         `json:"priceAsOf,omitempty"`
	ReportedShares        *ShareQuantity `json:"reportedShares,omitempty"`
	TrackedShares         ShareQuantity  `json:"trackedShares"`
	ReportedMarketValue   *USD           `json:"reportedMarketValue,omitempty"`
	TrackedMarketValue    *USD           `json:"trackedMarketValue,omitempty"`
	MarketValueDifference *USD           `json:"marketValueDifference,omitempty"`
	Status                string         `json:"status"`
	Reason                string         `json:"reason,omitempty"`
}

type ofxSecurityInfo struct {
	uniqueID     string
	uniqueIDType string
	ticker       string
	name         string
	kind         string
}

type ofxReportedPosition struct {
	symbol         string
	uniqueID       string
	priceAsOf      string
	shares         ShareQuantity
	hasShares      bool
	marketValue    *USD
	excludedReason string
}

type parsedOFXInvestmentStatement struct {
	brokerID   string
	accountID  string
	asOf       string
	rows       []parsedBrokerageRow
	positions  []ofxReportedPosition
	hasPosList bool
}

func normalizeSecurityAliases(raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		id := strings.TrimSpace(k)
		if !inventoryLabel(id) {
			return nil, contractjson.At("securityAliases", fmt.Errorf("invalid security identifier %q", k))
		}
		if _, dup := out[id]; dup {
			return nil, contractjson.At("securityAliases", fmt.Errorf("duplicate normalized security identifier %q", id))
		}
		sym := strings.ToUpper(strings.TrimSpace(v))
		if !inventoryLabel(sym) {
			return nil, contractjson.At("securityAliases", fmt.Errorf("securityAliases[%q] must be a valid uppercase ticker symbol", k))
		}
		out[id] = sym
	}
	return out, nil
}

func containsOFXDirective(s string) bool {
	upper := strings.ToUpper(s)
	return strings.Contains(upper, "<!DOCTYPE") || strings.Contains(upper, "<!ENTITY")
}

func validateOFXXMLPrologue(header string) error {
	if containsOFXDirective(header) {
		return errors.New("XML directives are not allowed in OFX documents")
	}
	if header == "" {
		return nil
	}
	decoder := xml.NewDecoder(strings.NewReader(header))
	tokens := 0
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		tokens++
		if tokens > ofxMaxXMLNodes {
			return fmt.Errorf("OFX XML prologue exceeds maximum of %d tokens", ofxMaxXMLNodes)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return errors.New("XML directives are not allowed in OFX documents")
		case xml.ProcInst, xml.Comment:
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return errors.New("unexpected content before OFX")
			}
		default:
			return errors.New("unexpected content before OFX")
		}
	}
}

func prepareOFXBody(input, missingErr string) (string, error) {
	if len(input) > ofxMaxBytes {
		return "", errors.New("statement exceeds 4 MiB")
	}
	if !utf8.ValidString(input) || strings.ContainsRune(input, 0) {
		return "", errors.New("OFX statement must contain valid UTF-8 text without NUL characters")
	}
	trimmed := strings.TrimPrefix(input, "\uFEFF")
	start := strings.Index(trimmed, "<OFX>")
	if start < 0 {
		if containsOFXDirective(trimmed) {
			return "", errors.New("XML directives are not allowed in OFX documents")
		}
		return "", errors.New(missingErr)
	}
	header, body := strings.TrimSpace(trimmed[:start]), strings.TrimSpace(trimmed[start:])
	switch {
	case strings.HasPrefix(header, "OFXHEADER:100"):
		if containsOFXDirective(header) {
			return "", errors.New("XML directives are not allowed in OFX documents")
		}
		body = closeLeaves(body)
	case header == "", strings.HasPrefix(header, "<?xml"), strings.HasPrefix(header, "<?OFX"):
		if err := validateOFXXMLPrologue(header); err != nil {
			return "", err
		}
	case containsOFXDirective(header):
		return "", errors.New("XML directives are not allowed in OFX documents")
	default:
		return "", errors.New("unsupported OFX header")
	}
	return body, nil
}

func decodeBoundedOFX(body string) (ofxNode, error) {
	decoder := xml.NewDecoder(strings.NewReader(body))
	var (
		stack   []ofxNode
		texts   [ofxMaxXMLDepth]strings.Builder
		root    ofxNode
		hasRoot bool
		nodes   int
	)
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ofxNode{}, err
		}
		switch t := tok.(type) {
		case xml.Directive:
			return ofxNode{}, errors.New("XML directives are not allowed in OFX documents")
		case xml.StartElement:
			if hasRoot && len(stack) == 0 {
				return ofxNode{}, errors.New("unexpected content after OFX")
			}
			nodes++
			if nodes > ofxMaxXMLNodes {
				return ofxNode{}, fmt.Errorf("OFX XML exceeds maximum of %d nodes", ofxMaxXMLNodes)
			}
			if len(stack)+1 > ofxMaxXMLDepth {
				return ofxNode{}, fmt.Errorf("OFX XML exceeds maximum nesting depth of %d", ofxMaxXMLDepth)
			}
			texts[len(stack)].Reset()
			stack = append(stack, ofxNode{XMLName: t.Name})
		case xml.EndElement:
			if len(stack) == 0 {
				return ofxNode{}, errors.New("unexpected XML closing tag")
			}
			top := len(stack) - 1
			node := stack[top]
			node.Text = texts[top].String()
			texts[top].Reset()
			stack = stack[:top]
			if top == 0 {
				root = node
				hasRoot = true
			} else {
				stack[top-1].Children = append(stack[top-1].Children, node)
			}
		case xml.ProcInst:
			if hasRoot && len(stack) == 0 {
				return ofxNode{}, errors.New("unexpected content after OFX")
			}
		case xml.CharData:
			if len(stack) == 0 {
				if strings.TrimSpace(string(t)) != "" {
					return ofxNode{}, errors.New("unexpected content outside OFX")
				}
				continue
			}
			texts[len(stack)-1].Write(t)
		}
	}
	if !hasRoot || root.XMLName.Local != "OFX" {
		return ofxNode{}, errors.New("expected OFX")
	}
	return root, nil
}

func parseOFXUSD(raw string, signed bool) (USD, error) {
	s := trimASCIIWhitespace(raw)
	if s == "" {
		return USD{}, errors.New("missing USD amount")
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
		if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
			return USD{}, errors.New("invalid USD amount sign")
		}
	}
	if !signed && strings.HasPrefix(s, "-") {
		return USD{}, errors.New("USD amount must be nonnegative")
	}
	if intPart, fracPart, hasDot := strings.Cut(s, "."); hasDot && len(fracPart) > 2 {
		for i := 2; i < len(fracPart); i++ {
			if fracPart[i] != '0' {
				return USD{}, errors.New("sub-cent USD amount is not supported")
			}
		}
		s = intPart + "." + fracPart[:2]
	}
	m, err := ParseUSD(s)
	if err != nil {
		return USD{}, err
	}
	if m.cents > csvMaxAmountCents || m.cents < -csvMaxAmountCents {
		return USD{}, errors.New("USD amount exceeds supported statement range")
	}
	return m, nil
}

func parseOFXShares(raw string, allowNegative, allowZero bool) (ShareQuantity, error) {
	s := trimASCIIWhitespace(raw)
	if s == "" {
		return ShareQuantity{}, errors.New("missing share quantity")
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
		if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
			return ShareQuantity{}, errors.New("invalid share quantity sign")
		}
	} else if strings.HasPrefix(s, "-") {
		if !allowNegative {
			return ShareQuantity{}, errors.New("share quantity must be nonnegative")
		}
		s = s[1:]
		if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
			return ShareQuantity{}, errors.New("invalid share quantity sign")
		}
	}
	q, err := ParseShareQuantity(s)
	if err != nil {
		return ShareQuantity{}, err
	}
	if !allowZero && q.cmp(ShareQuantity{}) <= 0 {
		return ShareQuantity{}, errors.New("supply positive shares")
	}
	return q, nil
}

func (n ofxNode) optionalValue(name string) (string, bool, error) {
	found := n.nodes(name)
	if len(found) == 0 {
		return "", false, nil
	}
	if len(found) > 1 {
		return "", false, fmt.Errorf("expected at most one %s inside %s", name, n.XMLName.Local)
	}
	if len(found[0].Children) > 0 {
		return "", false, fmt.Errorf("invalid %s", name)
	}
	v := strings.TrimSpace(found[0].Text)
	if v == "" {
		return "", false, nil
	}
	return v, true, nil
}

func parseOFXSecList(root ofxNode) (map[string]ofxSecurityInfo, error) {
	seclist := map[string]ofxSecurityInfo{}
	msgs := root.nodes("SECLISTMSGSRSV1")
	if len(msgs) == 0 {
		return seclist, nil
	}
	if len(msgs) > 1 {
		return nil, errors.New("expected at most one SECLISTMSGSRSV1")
	}
	list, err := msgs[0].one("SECLIST")
	if err != nil {
		return nil, err
	}
	if len(list.Children) > ofxMaxSecurities {
		return nil, fmt.Errorf("SECLIST exceeds maximum of %d securities", ofxMaxSecurities)
	}
	for _, entry := range list.Children {
		kind := entry.XMLName.Local
		switch kind {
		case "STOCKINFO", "MFINFO", "OPTINFO", "DEBTINFO", "OTHERINFO":
		default:
			return nil, fmt.Errorf("unsupported SECLIST entry %q", kind)
		}
		infoNode, err := entry.one("SECINFO")
		if err != nil {
			return nil, err
		}
		secIDNode, err := infoNode.one("SECID")
		if err != nil {
			return nil, err
		}
		uniqueID, err := secIDNode.value("UNIQUEID")
		if err != nil {
			return nil, err
		}
		uniqueIDType, err := secIDNode.value("UNIQUEIDTYPE")
		if err != nil {
			return nil, err
		}
		ticker, hasTicker, err := infoNode.optionalValue("TICKER")
		if err != nil {
			return nil, err
		}
		if hasTicker {
			ticker = strings.ToUpper(ticker)
			if !inventoryLabel(ticker) {
				return nil, fmt.Errorf("invalid TICKER %q for security %q", ticker, uniqueID)
			}
		}
		secName, _, err := infoNode.optionalValue("SECNAME")
		if err != nil {
			return nil, err
		}
		info := ofxSecurityInfo{
			uniqueID:     uniqueID,
			uniqueIDType: uniqueIDType,
			ticker:       ticker,
			name:         secName,
			kind:         kind,
		}
		if prev, exists := seclist[uniqueID]; exists {
			if prev.ticker != info.ticker || prev.kind != info.kind {
				return nil, fmt.Errorf("conflicting SECLIST entries for security %q", uniqueID)
			}
			continue
		}
		seclist[uniqueID] = info
	}
	return seclist, nil
}

func checkOFXUSDTag(node ofxNode) error {
	curNodes := node.nodes("CURRENCY")
	if len(curNodes) == 0 {
		return nil
	}
	if len(curNodes) > 1 {
		return fmt.Errorf("expected at most one CURRENCY inside %s", node.XMLName.Local)
	}
	sym, err := curNodes[0].value("CURSYM")
	if err != nil {
		return err
	}
	if sym != "USD" {
		return fmt.Errorf("non-USD transaction currency %q is not supported; provide USD statements", sym)
	}
	return nil
}

func parseOFXFeesAndTaxes(node ofxNode) (USD, bool, error) {
	var total USD
	for _, tag := range []string{"COMMISSION", "FEES", "LOAD"} {
		raw, ok, err := node.optionalValue(tag)
		if err != nil {
			return USD{}, false, err
		}
		if !ok {
			continue
		}
		v, err := parseOFXUSD(raw, false)
		if err != nil {
			return USD{}, false, fmt.Errorf("%s: %w", tag, err)
		}
		total, err = addMoney(total, v)
		if err != nil {
			return USD{}, false, err
		}
	}
	hasTax := false
	for _, tag := range []string{"TAXES", "WITHHOLDING"} {
		raw, ok, err := node.optionalValue(tag)
		if err != nil {
			return USD{}, false, err
		}
		if !ok {
			continue
		}
		v, err := parseOFXUSD(raw, true)
		if err != nil {
			return USD{}, false, fmt.Errorf("%s: %w", tag, err)
		}
		if v.cents != 0 {
			hasTax = true
		}
	}
	return total, hasTax, nil
}

func parseOFXInvestmentStatement(input string, rawAliases map[string]string) (parsedOFXInvestmentStatement, error) {
	var out parsedOFXInvestmentStatement
	body, err := prepareOFXBody(input, "missing OFX document; for a brokerage CSV statement supply csvPreset or csvMapping")
	if err != nil {
		return out, contractjson.At("statement", err)
	}
	aliases, err := normalizeSecurityAliases(rawAliases)
	if err != nil {
		return out, err
	}
	root, err := decodeBoundedOFX(body)
	if err != nil {
		return out, contractjson.At("statement", err)
	}

	hasInv := len(root.nodes("INVSTMTMSGSRSV1")) > 0
	hasBank := len(root.nodes("BANKMSGSRSV1")) > 0 || len(root.nodes("CREDITCARDMSGSRSV1")) > 0
	if !hasInv && hasBank {
		return out, contractjson.At("statement", errors.New("bank and credit-card OFX statements (BANKMSGSRSV1/CREDITCARDMSGSRSV1) are not brokerage statements; use preview-bank-statement or import-bank-statement"))
	}
	for _, child := range root.Children {
		switch child.XMLName.Local {
		case "SIGNONMSGSRSV1", "INVSTMTMSGSRSV1", "SECLISTMSGSRSV1":
		default:
			return out, contractjson.At("statement", errors.New("only a single investment statement (INVSTMTMSGSRSV1) is supported"))
		}
	}

	stmt := root
	for _, name := range []string{"INVSTMTMSGSRSV1", "INVSTMTTRNRS", "INVSTMTRS"} {
		stmt, err = stmt.one(name)
		if err != nil {
			return out, contractjson.At("statement", err)
		}
	}
	currency, err := stmt.value("CURDEF")
	if err != nil || currency != "USD" {
		return out, contractjson.At("statement", errors.New("provide a USD investment statement"))
	}
	if asOfRaw, ok, err := stmt.optionalValue("DTASOF"); err != nil {
		return out, contractjson.At("statement", err)
	} else if ok {
		asOf, err := statementDate(asOfRaw)
		if err != nil {
			return out, contractjson.At("statement", err)
		}
		out.asOf = asOf
	}
	acctNode, err := stmt.one("INVACCTFROM")
	if err != nil {
		return out, contractjson.At("statement", err)
	}
	if out.brokerID, err = acctNode.value("BROKERID"); err != nil {
		return out, contractjson.At("statement", err)
	}
	if out.accountID, err = acctNode.value("ACCTID"); err != nil {
		return out, contractjson.At("statement", err)
	}

	seclist, err := parseOFXSecList(root)
	if err != nil {
		return out, contractjson.At("statement", err)
	}
	resolveSecurity := func(parent ofxNode) (string, string, ofxSecurityInfo, error) {
		secID, err := parent.one("SECID")
		if err != nil {
			return "", "", ofxSecurityInfo{}, err
		}
		uniqueID, err := secID.value("UNIQUEID")
		if err != nil {
			return "", "", ofxSecurityInfo{}, err
		}
		uniqueIDType, err := secID.value("UNIQUEIDTYPE")
		if err != nil {
			return "", "", ofxSecurityInfo{}, err
		}
		info := seclist[uniqueID]
		if alias, ok := aliases[uniqueID]; ok {
			return alias, uniqueID, info, nil
		}
		if info.ticker != "" {
			return info.ticker, uniqueID, info, nil
		}
		return "", uniqueID, info, fmt.Errorf("unresolved OFX security %q (%s): missing TICKER in SECLIST and no securityAliases override", uniqueID, uniqueIDType)
	}

	// Parse INVTRANLIST transactions.
	tranLists := stmt.nodes("INVTRANLIST")
	if len(tranLists) > 1 {
		return out, contractjson.At("statement", errors.New("expected at most one INVTRANLIST"))
	}
	seenIDs := map[string]bool{}
	if len(tranLists) == 1 {
		list := tranLists[0]
		if raw, ok, err := list.optionalValue("DTSTART"); err != nil {
			return out, contractjson.At("statement", err)
		} else if ok {
			if _, err := statementDate(raw); err != nil {
				return out, contractjson.At("statement", err)
			}
		}
		if raw, ok, err := list.optionalValue("DTEND"); err != nil {
			return out, contractjson.At("statement", err)
		} else if ok {
			if _, err := statementDate(raw); err != nil {
				return out, contractjson.At("statement", err)
			}
		}

		txCount := 0
		for _, child := range list.Children {
			tag := child.XMLName.Local
			if tag == "DTSTART" || tag == "DTEND" {
				continue
			}
			txCount++
			if txCount > ofxMaxTransactions {
				return out, contractjson.At("statement", fmt.Errorf("OFX INVTRANLIST exceeds maximum of %d transactions", ofxMaxTransactions))
			}

			row, err := parseOFXTransaction(child, seenIDs, resolveSecurity)
			if err != nil {
				return out, contractjson.At("statement", err)
			}
			out.rows = append(out.rows, row)
		}
	}

	// Parse optional INVPOSLIST aggregate positions.
	posLists := stmt.nodes("INVPOSLIST")
	if len(posLists) > 1 {
		return out, contractjson.At("statement", errors.New("expected at most one INVPOSLIST"))
	}
	if len(posLists) == 1 {
		out.hasPosList = true
		posList := posLists[0]
		if len(posList.Children) > ofxMaxPositions {
			return out, contractjson.At("statement", fmt.Errorf("OFX INVPOSLIST exceeds maximum of %d positions", ofxMaxPositions))
		}
		for _, child := range posList.Children {
			pos, err := parseOFXPosition(child, resolveSecurity)
			if err != nil {
				return out, contractjson.At("statement", err)
			}
			out.positions = append(out.positions, pos)
		}
	}

	if len(out.rows) == 0 && !out.hasPosList {
		return out, contractjson.At("statement", errors.New("OFX investment statement requires at least one transaction in INVTRANLIST or position in INVPOSLIST"))
	}
	return out, nil
}

func parseOFXInvTran(parent ofxNode, seenIDs map[string]bool) (fitID, tradeDate, memo string, isReversal bool, err error) {
	tran, err := parent.one("INVTRAN")
	if err != nil {
		return "", "", "", false, err
	}
	fitID, err = tran.value("FITID")
	if err != nil {
		return "", "", "", false, err
	}
	if !inventoryLabel(fitID) {
		return "", "", "", false, fmt.Errorf("invalid FITID %q", fitID)
	}
	if seenIDs[fitID] {
		return "", "", "", false, fmt.Errorf("duplicate OFX FITID %q in statement", fitID)
	}
	seenIDs[fitID] = true

	dtTrade, err := tran.value("DTTRADE")
	if err != nil {
		return "", "", "", false, err
	}
	tradeDate, err = statementDate(dtTrade)
	if err != nil {
		return "", "", "", false, fmt.Errorf("FITID %q DTTRADE: %w", fitID, err)
	}
	if dtSettle, ok, err := tran.optionalValue("DTSETTLE"); err != nil {
		return "", "", "", false, err
	} else if ok {
		if _, err := statementDate(dtSettle); err != nil {
			return "", "", "", false, fmt.Errorf("FITID %q DTSETTLE: %w", fitID, err)
		}
	}
	memo, _, err = tran.optionalValue("MEMO")
	if err != nil {
		return "", "", "", false, err
	}
	if _, hasRev, err := tran.optionalValue("REVERSALFITID"); err != nil {
		return "", "", "", false, err
	} else if hasRev {
		isReversal = true
	}
	return fitID, tradeDate, memo, isReversal, nil
}

func parseOFXTransaction(
	node ofxNode,
	seenIDs map[string]bool,
	resolveSecurity func(ofxNode) (string, string, ofxSecurityInfo, error),
) (parsedBrokerageRow, error) {
	tag := node.XMLName.Local
	unsupported := func(id, date, symbol, kind, reason string, totalRaw string) parsedBrokerageRow {
		row := parsedBrokerageRow{
			id:                id,
			date:              date,
			kind:              kind,
			symbol:            symbol,
			unsupportedReason: reason,
		}
		if totalRaw != "" {
			if amt, err := parseOFXUSD(totalRaw, true); err == nil {
				row.amount, row.hasAmount = amt, true
			}
		}
		return row
	}

	switch tag {
	case "BUYSTOCK", "BUYMF":
		invBuy, err := node.one("INVBUY")
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		fitID, tradeDate, memo, isRev, err := parseOFXInvTran(invBuy, seenIDs)
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		if err := checkOFXUSDTag(invBuy); err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		symbol, _, secInfo, err := resolveSecurity(invBuy)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		totalRaw, _, _ := invBuy.optionalValue("TOTAL")
		buyType, hasBuyType, err := node.optionalValue("BUYTYPE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if hasBuyType && buyType != "BUY" && buyType != "BUYTOCOVER" {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: unsupported BUYTYPE %q", fitID, buyType)
		}
		comm, hasTax, err := parseOFXFeesAndTaxes(invBuy)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if isRev {
			return unsupported(fitID, tradeDate, symbol, "buy", "OFX transaction reversals (REVERSALFITID) are not supported in batch brokerage statement import", totalRaw), nil
		}
		if buyType == "BUYTOCOVER" {
			return unsupported(fitID, tradeDate, symbol, "buy", "short-covering BUYTOCOVER is not supported in v1; v1 tracks long taxable US-equity lots only", totalRaw), nil
		}
		if secInfo.kind == "OPTINFO" || secInfo.kind == "DEBTINFO" {
			return unsupported(fitID, tradeDate, symbol, "buy", fmt.Sprintf("OFX security type %s is not supported in v1; v1 tracks taxable US-equity lots and settled USD cash only", secInfo.kind), totalRaw), nil
		}
		if ex := detectBrokerageExclusion(symbol, tag, memo+" "+secInfo.name, "", "", ""); ex != "" {
			return unsupported(fitID, tradeDate, symbol, "buy", ex, totalRaw), nil
		}
		if hasTax {
			return unsupported(fitID, tradeDate, symbol, "buy", "tax withholding (TAXES/WITHHOLDING) is not supported in batch brokerage statement import", totalRaw), nil
		}
		unitsRaw, err := invBuy.value("UNITS")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		shares, err := parseOFXShares(unitsRaw, false, false)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q UNITS: %w", fitID, err)
		}
		priceRaw, err := invBuy.value("UNITPRICE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		price, err := parseOFXUSD(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %s requires a positive USD UNITPRICE", fitID, tag)
		}
		totalStr, err := invBuy.value("TOTAL")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		total, err := parseOFXUSD(totalStr, true)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q TOTAL: %w", fitID, err)
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		totalCost, err := addMoney(gross, comm)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if total.cents >= 0 || -total.cents != totalCost.cents {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %s TOTAL %s disagrees with -(units*unitPrice + fees) (-%s)", fitID, tag, total, totalCost)
		}
		return parsedBrokerageRow{
			id:            fitID,
			date:          tradeDate,
			kind:          "buy",
			symbol:        symbol,
			shares:        shares,
			hasShares:     true,
			price:         price,
			hasPrice:      true,
			commission:    comm,
			hasCommission: true,
			amount:        USDFromCents(-totalCost.cents),
			hasAmount:     true,
		}, nil

	case "SELLSTOCK", "SELLMF":
		invSell, err := node.one("INVSELL")
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		fitID, tradeDate, memo, isRev, err := parseOFXInvTran(invSell, seenIDs)
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		if err := checkOFXUSDTag(invSell); err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		symbol, _, secInfo, err := resolveSecurity(invSell)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		totalRaw, _, _ := invSell.optionalValue("TOTAL")
		sellType, hasSellType, err := node.optionalValue("SELLTYPE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if hasSellType && sellType != "SELL" && sellType != "SELLSHORT" {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: unsupported SELLTYPE %q", fitID, sellType)
		}
		comm, hasTax, err := parseOFXFeesAndTaxes(invSell)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if isRev {
			return unsupported(fitID, tradeDate, symbol, "sell", "OFX transaction reversals (REVERSALFITID) are not supported in batch brokerage statement import", totalRaw), nil
		}
		if sellType == "SELLSHORT" {
			return unsupported(fitID, tradeDate, symbol, "sell", "short sale SELLSHORT is not supported in v1; v1 tracks long taxable US-equity lots only", totalRaw), nil
		}
		if secInfo.kind == "OPTINFO" || secInfo.kind == "DEBTINFO" {
			return unsupported(fitID, tradeDate, symbol, "sell", fmt.Sprintf("OFX security type %s is not supported in v1; v1 tracks taxable US-equity lots and settled USD cash only", secInfo.kind), totalRaw), nil
		}
		if ex := detectBrokerageExclusion(symbol, tag, memo+" "+secInfo.name, "", "", ""); ex != "" {
			return unsupported(fitID, tradeDate, symbol, "sell", ex, totalRaw), nil
		}
		if hasTax {
			return unsupported(fitID, tradeDate, symbol, "sell", "tax withholding (TAXES/WITHHOLDING) is not supported in batch brokerage statement import", totalRaw), nil
		}
		unitsRaw, err := invSell.value("UNITS")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		shares, err := parseOFXShares(unitsRaw, true, false)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q UNITS: %w", fitID, err)
		}
		priceRaw, err := invSell.value("UNITPRICE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		price, err := parseOFXUSD(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %s requires a positive USD UNITPRICE", fitID, tag)
		}
		totalStr, err := invSell.value("TOTAL")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		total, err := parseOFXUSD(totalStr, true)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q TOTAL: %w", fitID, err)
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		netProceeds := USDFromCents(gross.cents - comm.cents)
		if netProceeds.cents < 0 {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: commission exceeds gross sale proceeds", fitID)
		}
		if total.cents != netProceeds.cents {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %s TOTAL %s disagrees with units*unitPrice - fees (%s)", fitID, tag, total, netProceeds)
		}
		return parsedBrokerageRow{
			id:            fitID,
			date:          tradeDate,
			kind:          "sell",
			symbol:        symbol,
			shares:        shares,
			hasShares:     true,
			price:         price,
			hasPrice:      true,
			commission:    comm,
			hasCommission: true,
			amount:        netProceeds,
			hasAmount:     true,
		}, nil

	case "INCOME":
		fitID, tradeDate, memo, isRev, err := parseOFXInvTran(node, seenIDs)
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		if err := checkOFXUSDTag(node); err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		symbol, _, secInfo, err := resolveSecurity(node)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		incomeType, err := node.value("INCOMETYPE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		totalStr, err := node.value("TOTAL")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		total, err := parseOFXUSD(totalStr, true)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q TOTAL: %w", fitID, err)
		}
		_, hasTax, err := parseOFXFeesAndTaxes(node)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		taxExempt, _, err := node.optionalValue("TAXEXEMPT")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if isRev {
			return unsupported(fitID, tradeDate, symbol, "unsupported", "OFX transaction reversals (REVERSALFITID) are not supported in batch brokerage statement import", totalStr), nil
		}
		if strings.EqualFold(taxExempt, "Y") {
			return unsupported(fitID, tradeDate, symbol, "unsupported", "tax-exempt income (TAXEXEMPT=Y) is not supported in v1; v1 tracks taxable USD equity dividends and sweep interest only", totalStr), nil
		}
		if secInfo.kind == "OPTINFO" || secInfo.kind == "DEBTINFO" {
			return unsupported(fitID, tradeDate, symbol, "unsupported", fmt.Sprintf("OFX security type %s is not supported in v1; v1 tracks taxable US-equity lots and settled USD cash only", secInfo.kind), totalStr), nil
		}
		if ex := detectBrokerageExclusion(symbol, incomeType, memo+" "+secInfo.name, "", "", ""); ex != "" {
			return unsupported(fitID, tradeDate, symbol, "unsupported", ex, totalStr), nil
		}
		if hasTax {
			return unsupported(fitID, tradeDate, symbol, "unsupported", "tax withholding (TAXES/WITHHOLDING) is not supported in batch brokerage statement import", totalStr), nil
		}
		switch incomeType {
		case "DIV":
			if total.cents <= 0 {
				return parsedBrokerageRow{}, fmt.Errorf("FITID %q: INCOME DIV requires a positive USD TOTAL", fitID)
			}
			return parsedBrokerageRow{
				id:           fitID,
				date:         tradeDate,
				kind:         "dividend",
				symbol:       symbol,
				amount:       total,
				hasAmount:    true,
				taxCharacter: "unknown",
			}, nil
		case "INTEREST":
			if total.cents <= 0 {
				return parsedBrokerageRow{}, fmt.Errorf("FITID %q: INCOME INTEREST requires a positive USD TOTAL", fitID)
			}
			return parsedBrokerageRow{
				id:        fitID,
				date:      tradeDate,
				kind:      "interest",
				amount:    total,
				hasAmount: true,
			}, nil
		default:
			return unsupported(fitID, tradeDate, symbol, "unsupported", fmt.Sprintf("OFX INCOME type %q is not supported in v1; only DIV and INTEREST are imported", incomeType), totalStr), nil
		}

	case "REINVEST":
		fitID, tradeDate, memo, isRev, err := parseOFXInvTran(node, seenIDs)
		if err != nil {
			return parsedBrokerageRow{}, err
		}
		if err := checkOFXUSDTag(node); err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		symbol, _, secInfo, err := resolveSecurity(node)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		incomeType, err := node.value("INCOMETYPE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		totalRaw, _, _ := node.optionalValue("TOTAL")
		comm, hasTax, err := parseOFXFeesAndTaxes(node)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		taxExempt, _, err := node.optionalValue("TAXEXEMPT")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		if isRev {
			return unsupported(fitID, tradeDate, symbol, "drip", "OFX transaction reversals (REVERSALFITID) are not supported in batch brokerage statement import", totalRaw), nil
		}
		if strings.EqualFold(taxExempt, "Y") {
			return unsupported(fitID, tradeDate, symbol, "drip", "tax-exempt reinvestment (TAXEXEMPT=Y) is not supported in v1", totalRaw), nil
		}
		if secInfo.kind == "OPTINFO" || secInfo.kind == "DEBTINFO" {
			return unsupported(fitID, tradeDate, symbol, "drip", fmt.Sprintf("OFX security type %s is not supported in v1; v1 tracks taxable US-equity lots and settled USD cash only", secInfo.kind), totalRaw), nil
		}
		if ex := detectBrokerageExclusion(symbol, incomeType, memo+" "+secInfo.name, "", "", ""); ex != "" {
			return unsupported(fitID, tradeDate, symbol, "drip", ex, totalRaw), nil
		}
		if hasTax {
			return unsupported(fitID, tradeDate, symbol, "drip", "tax withholding (TAXES/WITHHOLDING) is not supported in batch brokerage statement import", totalRaw), nil
		}
		if incomeType != "DIV" {
			return unsupported(fitID, tradeDate, symbol, "drip", fmt.Sprintf("OFX REINVEST income type %q is not supported in v1; only DIV reinvestments are imported", incomeType), totalRaw), nil
		}
		unitsRaw, err := node.value("UNITS")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		shares, err := parseOFXShares(unitsRaw, false, false)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q UNITS: %w", fitID, err)
		}
		priceRaw, err := node.value("UNITPRICE")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		price, err := parseOFXUSD(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: REINVEST requires a positive USD UNITPRICE", fitID)
		}
		totalStr, err := node.value("TOTAL")
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		total, err := parseOFXUSD(totalStr, true)
		if err != nil || total.cents == 0 {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: REINVEST requires a nonzero USD TOTAL", fitID)
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		reinvestCost, err := addMoney(gross, comm)
		if err != nil {
			return parsedBrokerageRow{}, fmt.Errorf("FITID %q: %w", fitID, err)
		}
		divAmount := reinvestCost
		if total.cents < 0 {
			if -total.cents != reinvestCost.cents {
				return parsedBrokerageRow{}, fmt.Errorf("FITID %q: REINVEST TOTAL %s disagrees with -(units*unitPrice + fees) (-%s)", fitID, total, reinvestCost)
			}
		} else {
			if total.cents < reinvestCost.cents {
				return parsedBrokerageRow{}, fmt.Errorf("FITID %q: REINVEST purchase and fees (%s) exceed dividend TOTAL (%s)", fitID, reinvestCost, total)
			}
			divAmount = total
		}
		return parsedBrokerageRow{
			id:            fitID,
			date:          tradeDate,
			kind:          "drip",
			symbol:        symbol,
			shares:        shares,
			hasShares:     true,
			price:         price,
			hasPrice:      true,
			commission:    comm,
			hasCommission: true,
			amount:        divAmount,
			hasAmount:     true,
			taxCharacter:  "unknown",
		}, nil

	default:
		// Surface unsupported OFX investment transaction types (e.g., BUYOPT, SELLOPT,
		// BUYDEBT, RETOFCAP, TRANSFER, SPLIT, INVBANKTRAN) as explicit unsupported-row
		// diagnostics so preview blocks import cleanly rather than silently skipping them.
		var fitID, dateISO, totalRaw string
		if tranNodes := node.nodes("INVTRAN"); len(tranNodes) == 1 {
			if id, ok, err := tranNodes[0].optionalValue("FITID"); err == nil && ok {
				if seenIDs[id] {
					return parsedBrokerageRow{}, fmt.Errorf("duplicate OFX FITID %q in statement", id)
				}
				seenIDs[id] = true
				fitID = id
			}
			if dt, ok, err := tranNodes[0].optionalValue("DTTRADE"); err == nil && ok {
				if parsed, err := statementDate(dt); err == nil {
					dateISO = parsed
				}
			}
		} else if stmtNodes := node.nodes("STMTTRN"); len(stmtNodes) == 1 {
			if id, ok, err := stmtNodes[0].optionalValue("FITID"); err == nil && ok {
				if seenIDs[id] {
					return parsedBrokerageRow{}, fmt.Errorf("duplicate OFX FITID %q in statement", id)
				}
				seenIDs[id] = true
				fitID = id
			}
			if dt, ok, err := stmtNodes[0].optionalValue("DTPOSTED"); err == nil && ok {
				if parsed, err := statementDate(dt); err == nil {
					dateISO = parsed
				}
			}
			totalRaw, _, _ = stmtNodes[0].optionalValue("TRNAMT")
		}
		if totalRaw == "" {
			totalRaw, _, _ = node.optionalValue("TOTAL")
		}
		return unsupported(fitID, dateISO, "", "unsupported", fmt.Sprintf("unsupported OFX investment transaction %q in v1", tag), totalRaw), nil
	}
}

func parseOFXPosition(
	node ofxNode,
	resolveSecurity func(ofxNode) (string, string, ofxSecurityInfo, error),
) (ofxReportedPosition, error) {
	tag := node.XMLName.Local
	switch tag {
	case "POSSTOCK", "POSMF", "POSOPT", "POSDEBT", "POSOTHER":
	default:
		return ofxReportedPosition{}, fmt.Errorf("unsupported INVPOSLIST entry %q", tag)
	}
	invPos, err := node.one("INVPOS")
	if err != nil {
		return ofxReportedPosition{}, err
	}
	if err := checkOFXUSDTag(invPos); err != nil {
		return ofxReportedPosition{}, err
	}
	symbol, uniqueID, secInfo, err := resolveSecurity(invPos)
	if err != nil {
		return ofxReportedPosition{}, err
	}
	var priceAsOf string
	if raw, ok, err := invPos.optionalValue("DTPRICEASOF"); err != nil {
		return ofxReportedPosition{}, err
	} else if ok {
		priceAsOf, err = statementDate(raw)
		if err != nil {
			return ofxReportedPosition{}, fmt.Errorf("position %s DTPRICEASOF: %w", symbol, err)
		}
	}
	posType, hasPosType, err := invPos.optionalValue("POSTYPE")
	if err != nil {
		return ofxReportedPosition{}, err
	}
	if hasPosType && posType != "LONG" && posType != "SHORT" {
		return ofxReportedPosition{}, fmt.Errorf("position %s: unsupported POSTYPE %q", symbol, posType)
	}
	unitsRaw, err := invPos.value("UNITS")
	if err != nil {
		return ofxReportedPosition{}, fmt.Errorf("position %s: %w", symbol, err)
	}
	if priceRaw, ok, err := invPos.optionalValue("UNITPRICE"); err != nil {
		return ofxReportedPosition{}, fmt.Errorf("position %s: %w", symbol, err)
	} else if ok {
		if _, err := ParseUnitPrice(strings.TrimPrefix(trimASCIIWhitespace(priceRaw), "+")); err != nil {
			return ofxReportedPosition{}, fmt.Errorf("position %s UNITPRICE: %w", symbol, err)
		}
	}
	var mktVal *USD
	if rawVal, ok, err := invPos.optionalValue("MKTVAL"); err != nil {
		return ofxReportedPosition{}, fmt.Errorf("position %s: %w", symbol, err)
	} else if ok {
		v, err := parseOFXUSD(rawVal, posType == "SHORT")
		if err != nil {
			return ofxReportedPosition{}, fmt.Errorf("position %s MKTVAL: %w", symbol, err)
		}
		mktVal = &v
	}

	pos := ofxReportedPosition{
		symbol:      symbol,
		uniqueID:    uniqueID,
		priceAsOf:   priceAsOf,
		marketValue: mktVal,
	}
	if posType == "SHORT" {
		if _, err := parseOFXShares(unitsRaw, true, true); err != nil {
			return ofxReportedPosition{}, fmt.Errorf("position %s UNITS: %w", symbol, err)
		}
		pos.excludedReason = "short position (POSTYPE=SHORT) is excluded from v1 long taxable US-equity lot tracking"
		return pos, nil
	}
	shares, err := parseOFXShares(unitsRaw, false, true)
	if err != nil {
		return ofxReportedPosition{}, fmt.Errorf("position %s UNITS: %w", symbol, err)
	}
	pos.shares, pos.hasShares = shares, true
	if tag == "POSOPT" || tag == "POSDEBT" || secInfo.kind == "OPTINFO" || secInfo.kind == "DEBTINFO" {
		pos.excludedReason = fmt.Sprintf("OFX position type %s is excluded from v1 taxable US-equity lot tracking", tag)
		return pos, nil
	}
	if ex := detectBrokerageExclusion(symbol, "", secInfo.name, "", "", ""); ex != "" {
		pos.excludedReason = ex
		return pos, nil
	}
	return pos, nil
}

func reconcileOFXPositions(positions []ofxReportedPosition, acct InvestmentAccount) ([]BrokeragePositionReconciliation, error) {
	type trackedAgg struct {
		shares ShareQuantity
		value  USD
		count  int
	}
	tracked := map[string]trackedAgg{}
	for _, h := range acct.Holdings {
		if h.Lot == nil || h.AssetClass != "us_equity" {
			continue
		}
		cur := tracked[h.Symbol]
		var err error
		cur.shares, err = addShares(cur.shares, h.Lot.Quantity())
		if err != nil {
			return nil, err
		}
		cur.value, err = addMoney(cur.value, h.Value)
		if err != nil {
			return nil, err
		}
		cur.count++
		tracked[h.Symbol] = cur
	}

	type reportedAgg struct {
		uniqueID       string
		priceAsOf      string
		shares         ShareQuantity
		hasShares      bool
		marketValue    USD
		hasMarketValue bool
		excludedReason string
	}
	reported := map[string]reportedAgg{}
	for _, p := range positions {
		cur, exists := reported[p.symbol]
		if !exists {
			agg := reportedAgg{
				uniqueID:       p.uniqueID,
				priceAsOf:      p.priceAsOf,
				shares:         p.shares,
				hasShares:      p.hasShares,
				excludedReason: p.excludedReason,
			}
			if p.marketValue != nil {
				agg.marketValue = *p.marketValue
				agg.hasMarketValue = true
			}
			reported[p.symbol] = agg
			continue
		}
		if p.priceAsOf > cur.priceAsOf {
			cur.priceAsOf = p.priceAsOf
		}
		if p.excludedReason != "" && cur.excludedReason == "" {
			cur.excludedReason = p.excludedReason
		}
		if p.hasShares && cur.hasShares {
			var err error
			cur.shares, err = addShares(cur.shares, p.shares)
			if err != nil {
				return nil, err
			}
		} else {
			cur.hasShares = false
		}
		if p.marketValue != nil && cur.hasMarketValue {
			var err error
			cur.marketValue, err = addMoney(cur.marketValue, *p.marketValue)
			if err != nil {
				return nil, err
			}
		} else if p.marketValue == nil {
			cur.hasMarketValue = false
		}
		reported[p.symbol] = cur
	}

	symbolsMap := map[string]bool{}
	for sym := range reported {
		symbolsMap[sym] = true
	}
	for sym := range tracked {
		symbolsMap[sym] = true
	}
	symbols := make([]string, 0, len(symbolsMap))
	for sym := range symbolsMap {
		symbols = append(symbols, sym)
	}
	slices.SortFunc(symbols, cmp.Compare)

	out := make([]BrokeragePositionReconciliation, 0, len(symbols))
	for _, sym := range symbols {
		rep, hasRep := reported[sym]
		trk, hasTrk := tracked[sym]

		item := BrokeragePositionReconciliation{
			Symbol:        sym,
			TrackedShares: trk.shares,
		}
		if hasRep {
			item.UniqueID = rep.uniqueID
			item.PriceAsOf = rep.priceAsOf
			if rep.hasShares {
				q := rep.shares
				item.ReportedShares = &q
			}
			if rep.hasMarketValue {
				mv := rep.marketValue
				item.ReportedMarketValue = &mv
			}
		}
		if hasTrk || (hasRep && rep.hasMarketValue) {
			tv := trk.value
			item.TrackedMarketValue = &tv
		}
		if item.ReportedMarketValue != nil && item.TrackedMarketValue != nil {
			diff := USDFromCents(item.ReportedMarketValue.cents - item.TrackedMarketValue.cents)
			item.MarketValueDifference = &diff
		}

		switch {
		case hasRep && rep.excludedReason != "":
			item.Status = "excluded"
			item.Reason = rep.excludedReason
		case hasRep && !hasTrk:
			if rep.shares.cmp(ShareQuantity{}) == 0 {
				item.Status = "matched"
			} else {
				item.Status = "missing_in_account"
				item.Reason = fmt.Sprintf("OFX INVPOSLIST reports %s shares of %s with no tracked lots in account; record opening lots with documented acquisition dates and cost basis rather than fabricating lots from aggregate positions", rep.shares, sym)
			}
		case !hasRep && hasTrk:
			item.Status = "missing_in_statement"
			item.Reason = fmt.Sprintf("account tracks %s shares of %s not reported in OFX INVPOSLIST", trk.shares, sym)
		case rep.shares == trk.shares:
			item.Status = "matched"
			if item.MarketValueDifference != nil && item.MarketValueDifference.cents != 0 {
				item.Reason = "share quantities match; market value difference reflects statement valuation versus last tracked lot valuation"
			}
		default:
			item.Status = "share_mismatch"
			item.Reason = fmt.Sprintf("OFX INVPOSLIST reports %s shares of %s while post-import tracked lots total %s shares; record opening lots with documented acquisition dates and cost basis rather than fabricating lots from aggregate positions", rep.shares, sym, trk.shares)
		}
		out = append(out, item)
	}
	return out, nil
}
