// Run with the unmodified Portfolio Performance 0.90.0 plugin jars as described in ../README.md.
import java.math.BigDecimal;
import java.time.*;
import java.util.*;
import name.abuchen.portfolio.model.*;
import name.abuchen.portfolio.money.*;
import name.abuchen.portfolio.snapshot.PerformanceIndex;
import name.abuchen.portfolio.util.Interval;

class PortfolioBenchmarkPeer {
  Client client = new Client();
  Portfolio portfolio = new Portfolio("Household");
  Account account = new Account("Cash");
  Security stock = new Security("Share 1", "USD");
  // The single-currency fixture must fail if the real engine requests another currency.
  CurrencyConverter usd =
      new CurrencyConverter() {
        public String getTermCurrency() {
          return "USD";
        }

        public CurrencyConverter with(String s) {
          if (!s.equals("USD")) throw new IllegalArgumentException(s);
          return this;
        }

        public ExchangeRate getRate(LocalDate d, String s) {
          if (!s.equals("USD")) throw new IllegalArgumentException(s);
          return new ExchangeRate(d, BigDecimal.ONE);
        }
      };

  PortfolioBenchmarkPeer() {
    client.setBaseCurrency("USD");
    account.setCurrencyCode("USD");
    portfolio.setReferenceAccount(account);
    client.addAccount(account);
    client.addPortfolio(portfolio);
    client.addSecurity(stock);
  }

  static LocalDate day(String s) {
    return LocalDate.parse(s);
  }

  static void mark(Security s, String d, double val) {
    s.addPrice(new SecurityPrice(day(d), Values.Quote.factorize(val)));
  }

  void cash(String d, long cents, AccountTransaction.Type kind) {
    account.addTransaction(
        new AccountTransaction(
            day(d).atTime(10, 0),
            "USD",
            cents,
            kind == AccountTransaction.Type.DIVIDENDS ? stock : null,
            kind));
  }

  void buy(String d, long cents, int shares, long fee) {
    BuySellEntry t = new BuySellEntry(portfolio, account);
    t.setType(PortfolioTransaction.Type.BUY);
    t.setDate(day(d).atTime(12, 0));
    t.setSecurity(stock);
    t.setCurrencyCode("USD");
    t.setShares(Values.Share.factorize(shares));
    t.setAmount(cents);
    if (fee != 0)
      t.getPortfolioTransaction()
          .addUnit(new Transaction.Unit(Transaction.Unit.Type.FEE, Money.of("USD", fee)));
    t.insert();
  }

  void compare(
      String tag,
      String begin,
      String end,
      Security reference,
      double expectedHouse,
      double expectedRef) {
    ArrayList<Exception> alerts = new ArrayList<>();
    PerformanceIndex c =
        PerformanceIndex.forClient(client, usd, Interval.of(day(begin), day(end)), alerts);
    double household = c.getFinalAccumulatedPercentage();
    double bench = PerformanceIndex.forSecurity(c, reference).getFinalAccumulatedPercentage();
    if (!alerts.isEmpty()
        || Math.abs(household - expectedHouse) > 1e-10
        || Math.abs(bench - expectedRef) > 1e-10)
      throw new AssertionError(tag + " " + alerts + " " + household + " " + bench);
    System.out.printf(
        Locale.ROOT,
        "{\"case\":\"%s\",\"householdReturn\":%.13f,\"benchmarkReturn\":%.13f,\"differencePoints\":%.13f}%n",
        tag,
        household,
        bench,
        (household - bench) * 100);
  }

  // Portfolio Performance’s published ten-share purchase with one modified fee.
  static void fee(int fee) {
    PortfolioBenchmarkPeer p = new PortfolioBenchmarkPeer();
    String b = "2021-01-14", e = "2021-01-15";
    mark(p.stock, b, 15.21);
    mark(p.stock, e, 15.05);
    p.cash(e, 15000 + fee, AccountTransaction.Type.DEPOSIT);
    p.buy(e, 15000 + fee, 10, fee);
    p.compare("fee-" + fee, b, e, p.stock, 150.50 / (150 + fee / 100.) - 1, 15.05 / 15.21 - 1);
  }

  // A real cash dividend and a price decline leave the total household balance unchanged.
  static void dividend() {
    PortfolioBenchmarkPeer p = new PortfolioBenchmarkPeer();
    String b = "2026-01-02", e = "2026-01-31";
    mark(p.stock, b, 100);
    mark(p.stock, e, 98);
    p.cash(b, 10000, AccountTransaction.Type.DEPOSIT);
    p.buy("2026-01-05", 10000, 1, 0);
    p.cash("2026-01-20", 200, AccountTransaction.Type.DIVIDENDS);
    p.compare("dividend-price-index", b, e, p.stock, 0, -.02);
    Security policy = new Security("Synthetic total-return index", "USD");
    p.client.addSecurity(policy);
    mark(policy, b, 100);
    mark(policy, e, 100);
    p.compare("dividend-reinvested-index", b, e, policy, 0, 0);
  }

  // Reinvest the July deposit at the contemporaneous price of 110.
  static void flow(int shares) {
    PortfolioBenchmarkPeer p = new PortfolioBenchmarkPeer();
    String b = "2024-12-31", m = "2025-06-30", flow = "2025-07-01", e = "2025-12-31";
    mark(p.stock, b, 100);
    mark(p.stock, m, 110);
    mark(p.stock, flow, 110);
    mark(p.stock, e, 99);
    p.cash(b, 10000, AccountTransaction.Type.DEPOSIT);
    p.buy(b, 10000, 1, 0);
    if (shares > 0) {
      p.cash(flow, 11000 * shares, AccountTransaction.Type.DEPOSIT);
      p.buy(flow, 11000 * shares, shares, 0);
    }
    p.compare("midyear-" + shares * 110, b, e, p.stock, -.01, -.01);
  }

  public static void main(String[] args) {
    fee(300);
    fee(0);
    dividend();
    flow(0);
    flow(9);
  }
}
