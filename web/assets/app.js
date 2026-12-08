/* Cluster Shared-Order Splitter — the local interface.
 *
 * Every rule lives in the Go package behind /api: the split, the quality
 * arithmetic and the payout are all worked out there and tested there. This
 * file reads the answers and draws them.
 *
 * Money travels as decimal strings ("2250.00") and is never parsed into a
 * float here. Everything is built with createElement and textContent, never
 * innerHTML: a member's name is whatever was typed and goes in as text. */
(function () {
  "use strict";

  /* ---------- helpers ---------- */

  function byId(id) { return document.getElementById(id); }
  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }
  function clear(node) { while (node.firstChild) node.removeChild(node.firstChild); }
  function td(text, className) { return el("td", className, text); }

  function flash(message, level) {
    var box = byId("flash");
    box.textContent = message || "";
    if (level) box.setAttribute("data-level", level); else box.removeAttribute("data-level");
    box.hidden = !message;
  }
  function fail(err) { flash(err && err.message ? err.message : String(err), "bad"); }

  function api(method, path, body) {
    var options = { method: method, headers: {} };
    if (body !== undefined) {
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    return fetch(path, options).then(function (response) {
      return response.json().then(function (payload) {
        if (!response.ok) throw new Error((payload && payload.error) || ("the tool returned " + response.status));
        return payload;
      });
    });
  }

  // "1234567.50" → "1,234,567.50", with the currency sign in front.
  function money(amount, currency) {
    var s = String(amount || "0.00");
    var neg = s.charAt(0) === "-";
    if (neg) s = s.slice(1);
    var parts = s.split(".");
    var whole = parts[0].replace(/\B(?=(\d{3})+(?!\d))/g, ",");
    var sign = currency === "PHP" ? "₱" : currency === "INR" ? "₹" : "";
    return (neg ? "−" : "") + sign + whole + "." + (parts[1] || "00");
  }

  // "12.5" → 1250 basis points, by string arithmetic.
  function pctToBP(raw) {
    var s = String(raw || "").trim();
    if (s === "") return 0;
    if (!/^\d{1,3}(\.\d{1,2})?$/.test(s)) throw new Error("\"" + raw + "\" is not a percentage like 10 or 12.5");
    var parts = s.split(".");
    var frac = (parts[1] || "") + "00";
    return parseInt(parts[0], 10) * 100 + parseInt(frac.slice(0, 2), 10);
  }
  function bpToPct(bp) {
    bp = bp || 0;
    var whole = Math.floor(bp / 100), frac = bp % 100;
    if (!frac) return String(whole);
    return whole + "." + (frac < 10 ? "0" + frac : String(frac)).replace(/0$/, "");
  }

  function intOf(id) {
    var v = byId(id).value.trim();
    return v === "" ? 0 : parseInt(v, 10);
  }

  var stateLabels = { ready: ["Ready to dispatch", "green"], short: ["Short", "red"], "in-progress": ["In progress", "amber"] };
  function stateChip(s) {
    var l = stateLabels[s] || [s, ""];
    return el("span", "chip " + l[1], l[0]);
  }

  /* ---------- state ---------- */

  var state = null;
  var plan = null;

  function memberName(id) {
    for (var i = 0; i < state.members.length; i++) if (state.members[i].id === id) return state.members[i].name;
    return id;
  }
  function orderById(id) {
    for (var i = 0; i < state.orders.length; i++) if (state.orders[i].id === id) return state.orders[i];
    return null;
  }

  function load() {
    return api("GET", "api/state").then(function (s) {
      state = s;
      byId("data-file").textContent = s.dataFile;
      byId("data-file-full").textContent = s.dataFile;
      if (!byId("split-asof").value) byId("split-asof").value = s.today;
      drawOrders();
      drawMembers();
      drawSettings();
      fillOrderSelects();
    }).catch(fail);
  }

  /* ---------- tabs ---------- */

  var tabs = Array.prototype.slice.call(document.querySelectorAll("[data-tab]"));
  function show(name) {
    tabs.forEach(function (b) {
      var on = b.getAttribute("data-tab") === name;
      b.setAttribute("aria-pressed", on ? "true" : "false");
      byId("panel-" + b.getAttribute("data-tab")).hidden = !on;
    });
    flash("");
    if (name === "split") drawPlan();
    if (name === "track") drawTrack();
    if (name === "pay") drawPay();
  }
  tabs.forEach(function (b) { b.addEventListener("click", function () { show(b.getAttribute("data-tab")); }); });

  function fillOrderSelects() {
    ["split-order", "track-order", "pay-order"].forEach(function (id) {
      var select = byId(id), keep = select.value;
      clear(select);
      state.orders.forEach(function (o) {
        var opt = el("option", null, o.id + " · " + o.product + " (" + o.quantity + ")");
        opt.value = o.id;
        select.appendChild(opt);
      });
      if (keep && orderById(keep)) select.value = keep;
    });
    var skills = {};
    state.members.forEach(function (m) { (m.skills || []).forEach(function (s) { skills[s.name] = true; }); });
    var list = byId("skill-list");
    clear(list);
    Object.keys(skills).sort().forEach(function (s) { var o = el("option"); o.value = s; list.appendChild(o); });
  }

  /* ---------- orders ---------- */

  function drawOrders() {
    var body = byId("orders-table").tBodies[0];
    clear(body);
    byId("orders-empty").hidden = state.orders.length > 0;
    state.orders.forEach(function (o) {
      var tr = el("tr");
      tr.appendChild(td(o.id, "mono"));
      var product = td(o.product);
      product.appendChild(el("span", "sub2", (o.buyer ? o.buyer + " · " : "") + money(o.unitPrice, o.currency) + " a piece, members " + money(o.effectiveRate, o.currency)));
      tr.appendChild(product);
      tr.appendChild(td(o.skill + (o.minGrade > 1 ? " ≥" + o.minGrade : "")));
      tr.appendChild(td(o.quantity, "num"));
      tr.appendChild(td(o.accepted, "num"));
      tr.appendChild(td(o.unallocated, "num"));
      tr.appendChild(td(o.due + (o.dispatched ? " (sent " + o.dispatched + ")" : ""), "mono"));
      var st = td(""); st.appendChild(stateChip(o.state)); tr.appendChild(st);
      var acts = td("", "acts");
      acts.appendChild(button("Split", function () { byId("split-order").value = o.id; show("split"); }));
      acts.appendChild(button("Edit", function () { editOrder(o); }));
      acts.appendChild(button("Delete", function () {
        if (!window.confirm("Delete order " + o.id + " and all its lots?")) return;
        api("DELETE", "api/order?id=" + encodeURIComponent(o.id)).then(function () { flash("Order deleted.", "ok"); load(); }).catch(fail);
      }, "danger"));
      tr.appendChild(acts);
      body.appendChild(tr);
    });
  }

  function button(label, onClick, className) {
    var b = el("button", className, label);
    b.type = "button";
    b.addEventListener("click", onClick);
    return b;
  }

  function editOrder(o) {
    byId("order-form-title").textContent = "Edit order " + o.id;
    byId("o-id").value = o.id;
    byId("o-product").value = o.product;
    byId("o-buyer").value = o.buyer;
    byId("o-skill").value = o.skill;
    byId("o-grade").value = String(o.minGrade || 1);
    byId("o-qty").value = o.quantity;
    byId("o-currency").value = o.currency;
    byId("o-price").value = o.unitPrice;
    byId("o-retention").value = bpToPct(o.retention);
    byId("o-rate").value = o.memberRate === "0.00" ? "" : o.memberRate;
    byId("o-due").value = o.due;
    byId("o-minlot").value = o.minLot || "";
    byId("o-dispatched").value = o.dispatched || "";
    byId("o-notes").value = o.notes || "";
    byId("o-product").focus();
  }

  byId("order-reset").addEventListener("click", function () {
    byId("order-form-title").textContent = "Add an order";
    byId("o-id").value = "";
  });

  byId("order-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var body;
    try {
      body = {
        id: byId("o-id").value, product: byId("o-product").value, buyer: byId("o-buyer").value,
        skill: byId("o-skill").value, minGrade: intOf("o-grade"), quantity: intOf("o-qty"),
        currency: byId("o-currency").value, unitPrice: byId("o-price").value.trim() || "0",
        retention: pctToBP(byId("o-retention").value), memberRate: byId("o-rate").value.trim() || "0",
        due: byId("o-due").value, minLot: intOf("o-minlot"), dispatched: byId("o-dispatched").value,
        notes: byId("o-notes").value
      };
    } catch (err) { fail(err); return; }
    api("PUT", "api/order", body).then(function (saved) {
      flash("Saved order " + saved.id + ".", "ok");
      byId("order-form").reset();
      byId("order-reset").click();
      return load();
    }).catch(fail);
  });

  byId("load-example").addEventListener("click", function () {
    api("POST", "api/example").then(function () { flash("Example loaded: four weavers and one 60-saree order. Open Split an order.", "ok"); load(); }).catch(fail);
  });

  /* ---------- split ---------- */

  function drawPlan() {
    var box = byId("split-body"), commit = byId("split-commit");
    clear(box);
    commit.disabled = true;
    var id = byId("split-order").value;
    if (!id) { box.appendChild(el("p", "empty", "Add an order first.")); return; }
    var q = "api/plan?order=" + encodeURIComponent(id) + "&mode=" + byId("split-mode").value +
      (byId("split-asof").value ? "&asOf=" + byId("split-asof").value : "");
    api("GET", q).then(function (p) {
      plan = p;
      var o = orderById(id);
      var counts = el("div", "counts");
      [[p.toAllocate, "to place", ""], [p.allocated, "planned", "green"], [p.shortfall, "no one free", p.shortfall ? "red" : ""],
       [p.days, "days to " + p.finishBy, ""]].forEach(function (c) {
        var d = el("div", "c " + c[2]); d.appendChild(el("div", "n", c[0])); d.appendChild(el("div", "l", c[1])); counts.appendChild(d);
      });
      box.appendChild(counts);
      if (p.warnings.length) {
        var ul = el("ul", "warnings");
        p.warnings.forEach(function (w) { ul.appendChild(el("li", null, w)); });
        box.appendChild(ul);
      }
      if (!p.lines.length) return;
      var wrap = el("div", "tablewrap"), table = el("table", "breakdown board"), head = el("tr");
      ["Member", "Grade", "Per week", "Can make", "Already owes", "Free", "Lot", "At " + money(p.rate, o.currency)].forEach(function (h, i) {
        head.appendChild(el("th", i > 1 ? "num" : null, h));
      });
      var thead = el("thead"); thead.appendChild(head); table.appendChild(thead);
      var body = el("tbody");
      p.lines.forEach(function (l) {
        var tr = el("tr");
        tr.appendChild(td(l.name)); tr.appendChild(td(l.grade));
        tr.appendChild(td(l.weeklyCapacity, "num")); tr.appendChild(td(l.capacity, "num"));
        tr.appendChild(td(l.load, "num")); tr.appendChild(td(l.available, "num"));
        var cell = td("", "num"), input = el("input", "qty");
        input.type = "number"; input.min = "0"; input.step = "1"; input.value = l.quantity;
        input.setAttribute("data-member", l.memberId);
        input.setAttribute("aria-label", "Lot for " + l.name);
        cell.appendChild(input); tr.appendChild(cell);
        tr.appendChild(td(money(l.amount, o.currency), "num"));
        body.appendChild(tr);
      });
      p.excluded.forEach(function (l) {
        var tr = el("tr", "out");
        tr.appendChild(td(l.name)); tr.appendChild(td(l.grade || "—"));
        var why = td(l.reason); why.colSpan = 6; tr.appendChild(why);
        body.appendChild(tr);
      });
      table.appendChild(body); wrap.appendChild(table); box.appendChild(wrap);
      commit.disabled = false;
    }).catch(fail);
  }
  ["split-order", "split-mode", "split-asof"].forEach(function (id) { byId(id).addEventListener("change", drawPlan); });

  byId("split-commit").addEventListener("click", function () {
    var lots = [];
    Array.prototype.forEach.call(document.querySelectorAll("#split-body input[data-member]"), function (input) {
      var n = parseInt(input.value, 10);
      if (n > 0) lots.push({ memberId: input.getAttribute("data-member"), quantity: n });
    });
    api("POST", "api/split", { order: byId("split-order").value, lots: lots }).then(function (r) {
      flash("Assigned " + r.created.length + " lots. Track them under Track & quality check.", "ok");
      return load().then(drawPlan);
    }).catch(fail);
  });

  /* ---------- track ---------- */

  var statuses = ["assigned", "weaving", "delivered", "checked", "paid", "cancelled"];

  function numInput(value, label) {
    var i = el("input", "qty"); i.type = "number"; i.min = "0"; i.step = "1"; i.value = value;
    i.setAttribute("aria-label", label); return i;
  }

  function drawTrack() {
    var body = byId("track-table").tBodies[0], counts = byId("track-counts");
    clear(body); clear(counts);
    var id = byId("track-order").value;
    if (!id) return;
    api("GET", "api/consolidation?order=" + encodeURIComponent(id)).then(function (c) {
      [[c.ordered, "ordered", ""], [c.accepted, "accepted", "green"], [c.rejected, "rejected", c.rejected ? "red" : ""],
       [c.outstanding, "still owed", "amber"], [c.unallocated, "unplaced", c.unallocated ? "red" : ""],
       [bpToPct(c.passRate) + "%", "QC pass", ""]].forEach(function (x) {
        var d = el("div", "c " + x[2]); d.appendChild(el("div", "n", x[0])); d.appendChild(el("div", "l", x[1])); counts.appendChild(d);
      });
      c.lines.forEach(function (s) {
        var tr = el("tr", s.late ? "late" : null);
        tr.appendChild(td(s.id, "mono"));
        var who = td(s.memberName);
        if (s.late) who.appendChild(el("span", "sub2", "late: still owes " + s.remaining + " after " + c.finishBy));
        tr.appendChild(who);
        var qty = numInput(s.quantity, "Pieces given"), cq = td("", "num"); cq.appendChild(qty); tr.appendChild(cq);
        var sel = el("select"); sel.setAttribute("aria-label", "Status");
        statuses.forEach(function (st) { var o = el("option", null, st); o.value = st; sel.appendChild(o); });
        sel.value = s.status;
        var cs = td(""); cs.appendChild(sel); tr.appendChild(cs);
        var dl = numInput(s.delivered, "Delivered"), ac = numInput(s.accepted, "Accepted"), rj = numInput(s.rejected, "Rejected");
        [dl, ac, rj].forEach(function (i) { var c2 = td("", "num"); c2.appendChild(i); tr.appendChild(c2); });
        var adv = el("input", "qty"); adv.type = "text"; adv.inputMode = "decimal"; adv.value = s.advance; adv.setAttribute("aria-label", "Advance");
        var ca = td(""); ca.appendChild(adv); tr.appendChild(ca);
        var notes = el("input", "note"); notes.type = "text"; notes.value = s.qcNotes || ""; notes.setAttribute("aria-label", "QC notes");
        var cn = td(""); cn.appendChild(notes); tr.appendChild(cn);
        var acts = td("", "acts");
        acts.appendChild(button("Save", function () {
          api("PUT", "api/suborder", {
            id: s.id, orderId: s.orderId, memberId: s.memberId, rate: s.rate, assignedOn: s.assignedOn, paidOn: s.paidOn,
            quantity: parseInt(qty.value, 10) || 0, status: sel.value,
            delivered: parseInt(dl.value, 10) || 0, accepted: parseInt(ac.value, 10) || 0, rejected: parseInt(rj.value, 10) || 0,
            advance: adv.value.trim() || "0", qcNotes: notes.value
          }).then(function () { flash("Saved " + s.id + ".", "ok"); return load().then(drawTrack); }).catch(fail);
        }));
        tr.appendChild(acts);
        body.appendChild(tr);
      });
    }).catch(fail);
  }
  byId("track-order").addEventListener("change", drawTrack);

  /* ---------- consolidate & pay ---------- */

  function drawPay() {
    var verdict = byId("pay-verdict"), body = byId("pay-table").tBodies[0], notes = byId("pay-notes");
    clear(verdict); clear(body); clear(notes);
    var id = byId("pay-order").value;
    if (!id) return;
    byId("pay-csv").href = "api/payout.csv?order=" + encodeURIComponent(id);
    byId("dispatch-csv").href = "api/dispatch.csv?order=" + encodeURIComponent(id);
    Promise.all([api("GET", "api/consolidation?order=" + encodeURIComponent(id)), api("GET", "api/payout?order=" + encodeURIComponent(id))])
      .then(function (r) {
        var c = r[0], p = r[1], cur = p.currency;
        var box = el("div", "verdict " + (c.state === "ready" ? "yes" : c.state === "short" ? "no" : "wait"));
        box.appendChild(el("div", "v", c.state === "ready" ? "Ready to dispatch " + c.dispatchable + " pieces"
          : c.state === "short" ? "Short by " + (c.ordered - c.accepted) + " pieces — split the gap again"
          : c.accepted + " of " + c.ordered + " accepted, " + c.outstanding + " still being made"));
        box.appendChild(el("div", "sub", "Revenue on dispatchable pieces " + money(p.revenue, cur) + " · members gross " + money(p.gross, cur) +
          " · retained by the cluster " + money(p.retained, cur) + " · tax " + money(p.tax, cur) + " · advances " + money(p.advances, cur) +
          " · still to pay " + money(p.stillDue, cur) + " · already paid " + money(p.alreadyPaid, cur)));
        verdict.appendChild(box);
        p.lines.forEach(function (l) {
          var tr = el("tr");
          tr.appendChild(td(l.subOrderId, "mono"));
          var who = td(l.memberName);
          if (l.taxRegistered) who.appendChild(el("span", "sub2", "tax-registered" + (l.taxId ? " · " + l.taxId : "")));
          tr.appendChild(who);
          tr.appendChild(td(l.accepted, "num"));
          [l.rate, l.gross, l.tax, l.advance, l.payable].forEach(function (m) { tr.appendChild(td(money(m, cur), "num")); });
          tr.appendChild(td(l.status + (l.paidOn ? " " + l.paidOn : "")));
          body.appendChild(tr);
        });
        var total = el("tr", "total");
        total.appendChild(td("Total")); total.appendChild(td("")); total.appendChild(td(""));
        total.appendChild(td(""));
        [p.gross, p.tax, p.advances, p.payable].forEach(function (m) { total.appendChild(td(money(m, cur), "num")); });
        total.appendChild(td(""));
        body.appendChild(total);
        p.notes.forEach(function (n) { notes.appendChild(el("li", null, n)); });
      }).catch(fail);
  }
  byId("pay-order").addEventListener("change", drawPay);
  byId("pay-print").addEventListener("click", function () { window.print(); });

  /* ---------- members ---------- */

  function skillText(skills) {
    return (skills || []).map(function (s) { return s.name + ":" + s.grade; }).join(", ");
  }
  function parseSkills(raw) {
    return raw.split(",").map(function (part) { return part.trim(); }).filter(Boolean).map(function (part) {
      var bits = part.split(":");
      var grade = bits.length > 1 ? parseInt(bits[1], 10) : 1;
      if (!(grade >= 1 && grade <= 3)) throw new Error("\"" + part + "\": give a grade of 1, 2 or 3 after the colon");
      return { name: bits[0].trim(), grade: grade };
    });
  }

  function drawMembers() {
    var body = byId("members-table").tBodies[0];
    clear(body);
    byId("members-empty").hidden = state.members.length > 0;
    var stats = {};
    state.stats.forEach(function (s) { stats[s.memberId] = s; });
    state.members.forEach(function (m) {
      var st = stats[m.id] || {}, tr = el("tr", m.active ? null : "out");
      tr.appendChild(td(m.id, "mono"));
      var name = td(m.name);
      if (m.location || !m.active) name.appendChild(el("span", "sub2", (m.location || "") + (m.active ? "" : " · inactive")));
      tr.appendChild(name);
      tr.appendChild(td(skillText(m.skills)));
      tr.appendChild(td(m.weeklyCapacity, "num"));
      tr.appendChild(td(st.load || 0, "num"));
      tr.appendChild(td(st.accepted + st.rejected ? bpToPct(st.passRate) + "%" : "—", "num"));
      tr.appendChild(td(m.taxRegistered ? "registered" : "—"));
      var acts = td("", "acts");
      acts.appendChild(button("Edit", function () { editMember(m); }));
      acts.appendChild(button("Delete", function () {
        if (!window.confirm("Delete " + m.name + "?")) return;
        api("DELETE", "api/member?id=" + encodeURIComponent(m.id)).then(function () { flash("Member deleted.", "ok"); load(); }).catch(fail);
      }, "danger"));
      tr.appendChild(acts);
      body.appendChild(tr);
    });
  }

  function editMember(m) {
    byId("member-form-title").textContent = "Edit " + m.id;
    byId("m-id").value = m.id;
    byId("m-name").value = m.name;
    byId("m-location").value = m.location || "";
    byId("m-skills").value = skillText(m.skills);
    byId("m-capacity").value = m.weeklyCapacity;
    byId("m-taxid").value = m.taxId || "";
    byId("m-udyam").value = m.udyam || "";
    byId("m-active").checked = m.active;
    byId("m-taxreg").checked = m.taxRegistered;
    byId("m-notes").value = m.notes || "";
    byId("m-name").focus();
  }
  byId("member-reset").addEventListener("click", function () {
    byId("member-form-title").textContent = "Add a member";
    byId("m-id").value = "";
  });

  byId("member-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var body;
    try {
      body = {
        id: byId("m-id").value, name: byId("m-name").value, location: byId("m-location").value,
        skills: parseSkills(byId("m-skills").value), weeklyCapacity: intOf("m-capacity"),
        active: byId("m-active").checked, taxRegistered: byId("m-taxreg").checked,
        taxId: byId("m-taxid").value, udyam: byId("m-udyam").value, notes: byId("m-notes").value
      };
    } catch (err) { fail(err); return; }
    api("PUT", "api/member", body).then(function (saved) {
      flash("Saved " + saved.name + " as " + saved.id + ".", "ok");
      byId("member-form").reset();
      byId("member-reset").click();
      byId("m-active").checked = true;
      return load();
    }).catch(fail);
  });

  /* ---------- settings ---------- */

  function drawSettings() {
    var s = state.settings, ph = s.market === "PH";
    byId("s-name").value = s.clusterName || "";
    byId("s-market").value = s.market;
    byId("s-taxid").value = s.taxId || "";
    byId("s-udyam").value = s.udyam || "";
    byId("s-buffer").value = s.bufferDays;
    byId("s-tax").value = bpToPct(s.memberTaxRate);
    byId("s-udyam-field").hidden = ph;
    byId("m-udyam-field").hidden = ph;
    byId("s-taxid-label").firstChild.textContent = ph ? "Cluster TIN " : "Cluster GSTIN ";
    byId("m-taxid-label").firstChild.textContent = ph ? "TIN " : "GSTIN ";
    byId("o-currency").value = ph ? "PHP" : "INR";
  }

  byId("settings-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var body;
    try {
      body = {
        clusterName: byId("s-name").value, market: byId("s-market").value, taxId: byId("s-taxid").value,
        udyam: byId("s-market").value === "PH" ? "" : byId("s-udyam").value,
        bufferDays: intOf("s-buffer"), memberTaxRate: pctToBP(byId("s-tax").value)
      };
    } catch (err) { fail(err); return; }
    api("PUT", "api/settings", body).then(function () { flash("Settings saved.", "ok"); load(); }).catch(fail);
  });

  load();
})();
