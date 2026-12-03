(() => {
  const table = document.getElementById("positions");
  if (!table) return;
  const tbody = table.tBodies[0];
  const rows = Array.from(tbody.rows);
  const headings = Array.from(table.tHead.rows[0].cells);
  const search = document.getElementById("search");
  const outcome = document.getElementById("outcome");
  const closing = document.getElementById("closing");
  let sort = table.dataset.sort;
  let direction = table.dataset.direction;

  function compare(a, b) { return a < b ? -1 : a > b ? 1 : 0; }
  // Go orders UTF-8 strings by code point. JS otherwise compares UTF-16 units.
  function symbols(a, b) {
    const left = Array.from(a), right = Array.from(b);
    for (let i = 0; i < Math.min(left.length, right.length); i++) {
      const order = compare(left[i].codePointAt(0), right[i].codePointAt(0));
      if (order) return order;
    }
    return compare(left.length, right.length);
  }
  function compareRows(a, b) {
    const x = a.dataset, y = b.dataset;
    let order = 0;
    if (sort === "symbol") order = symbols(x.symbol, y.symbol);
    else if (sort === "personalReturn") {
      if ((x.rate === "") !== (y.rate === "")) return x.rate === "" ? 1 : -1;
      order = compare(Number(x.rate), Number(y.rate));
    } else order = compare(BigInt(x[sort]), BigInt(y[sort]));
    if (direction === "descending") order = -order;
    return order || symbols(x.symbol, y.symbol);
  }
  function money(minor) {
    const digits = Number(table.dataset.precision);
    const magnitude = String(minor < 0n ? -minor : minor).padStart(digits + 1, "0");
    const amount = digits ? magnitude.slice(0, -digits) + "." + magnitude.slice(-digits) : magnitude;
    return (minor < 0n ? "-" : "") + amount + " " + table.dataset.currency;
  }
  function update() {
    let displayed = 0, gain = 0n;
    const needle = search.value.trim().toLowerCase();
    for (const row of rows.sort(compareRows)) {
      const data = row.dataset, amount = BigInt(data.gain);
      const sign = amount < 0n ? "loss" : amount > 0n ? "gain" : "flat";
      const closingValue = BigInt(data.closing) === 0n ? "zero" : "positive";
      row.hidden = !data.symbol.toLowerCase().includes(needle) ||
        (outcome.value !== "all" && outcome.value !== sign) ||
        (closing.value !== "all" && closing.value !== closingValue);
      if (!row.hidden) { displayed++; gain += amount; }
      tbody.appendChild(row);
    }
    for (const h of headings) {
      if (h.dataset.key === sort) h.setAttribute("aria-sort", direction);
      else h.removeAttribute("aria-sort");
    }
    document.getElementById("subtotal").textContent = money(gain);
    document.getElementById("count").textContent = displayed + (displayed === 1 ? " security displayed" : " securities displayed");
    document.getElementById("empty").hidden = displayed !== 0;
  }
  for (const h of headings) {
    const button = document.createElement("button");
    button.type = "button"; button.textContent = h.textContent;
    button.addEventListener("click", () => {
      const key = h.dataset.key;
      direction = sort === key ? (direction === "ascending" ? "descending" : "ascending") :
        (key === "symbol" ? "ascending" : "descending");
      sort = key; update();
    });
    h.replaceChildren(button);
  }
  search.addEventListener("input", update);
  outcome.addEventListener("change", update);
  closing.addEventListener("change", update);
  for (const box of document.querySelectorAll("[data-column]")) {
    box.addEventListener("change", () => {
      const col = box.dataset.column;
      for (const cell of table.querySelectorAll('[data-key="' + col + '"],[data-col="' + col + '"]')) cell.hidden = !box.checked;
    });
  }
  update();
  document.querySelector(".interactive").hidden = false;
})();
