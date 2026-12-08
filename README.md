# Cluster Shared-Order Splitter

Part of **[Open MSME](https://sreenivas-sadhu-prabhakara.github.io/openmsme/)** — free, open-source tools for micro and small businesses in India and the Philippines.

A cluster lands a bulk order too big for one weaver; splitting it across members and tracking each sub-order happens on chaotic WhatsApp threads. This single-binary tool splits a master order across members **by capacity and skill**, tracks each sub-order's **status and quality**, then **consolidates for delivery and payout**.

Explainer: <https://sreenivas-sadhu-prabhakara.github.io/cluster-shared-order-splitter/>

## What it does

- **Member roll** — each member's skills with a grade of 1–3, weekly capacity in pieces, active flag, GST/VAT registration, GSTIN/TIN and Udyam number (optional, shape-checked).
- **Master orders** — product, required skill and minimum grade, quantity, buyer's price, the cluster's retention %, an optional member-rate override, due date and minimum lot.
- **Split** — free capacity per member = weekly capacity × days to the finish-by date (due date less your QC/packing buffer) ÷ 7, less pieces still owed on open lots. Two modes: *proportional to free capacity* (largest-remainder rounding, shares add up exactly; shares below the minimum lot are dropped and re-spread) or *fewest members* (fill the largest free capacity first). Reports any shortfall and why each member was left out. Lots can be edited before assigning; skill, grade, activity and the unplaced total are enforced on commit.
- **Tracking and QC** — each lot goes assigned → weaving → delivered → checked → paid (or cancelled), with pieces delivered, accepted and rejected, advances and QC notes. Lots open past the finish-by date are flagged late. A lot checked short or cancelled releases its missing pieces to be split again. Paid lots become read-only records.
- **Consolidate and pay** — ready / in progress / short verdict; pass rate; payout per member = accepted × rate + tax (registered members only, at your rate) − advances; the cluster's retained share on dispatchable pieces. Payout sheet and packing list download as CSV (cells that would be spreadsheet formulas are neutralised).

All money is integer paise/centavos; rates are basis points; amounts travel as decimal strings. No floats touch money.

## Who it's for

Handloom clusters, weavers' cooperatives, OTOP groups and aggregators in India and the Philippines — the coordinator who takes the buyer's order and has to share it fairly among twenty looms, chase the lots, check the cloth and pay everyone correctly.

## The named rules it implements

| Rule | Instrument | What the tool does |
| --- | --- | --- |
| A GST-registered supplier charges GST on taxable supplies; an unregistered one does not | Central Goods and Services Tax Act, 2017 | Adds tax only to registered members' payouts, at a rate **you** set (default 0 — check current rules for the product) |
| GSTIN structure: state code + PAN + entity number + `Z` + check character | GST registration | Verifies shape and the base-36 check character (typo check only) |
| Udyam registration number `UDYAM-XX-00-0000000` | Micro, Small and Medium Enterprises Development Act, 2006 (Udyam registration) | Records and shape-checks cluster and member numbers |
| TIN; VAT on a VAT-registered member's supply | National Internal Revenue Code of 1997 (Philippines) | Shape-checks the TIN; the same member-tax setting carries VAT at the rate you enter |
| Cooperatives govern member payments and retention through their bylaws | Philippine Cooperative Code of 2008 (RA 9520); state co-operative societies acts / Multi-State Co-operative Societies Act, 2002 (India) | Retention % is a per-order parameter you set; no statutory percentage is encoded |

## Install and run

Go 1.25 or later, standard library only.

```sh
go build -o cluster-shared-order-splitter .
./cluster-shared-order-splitter            # open http://127.0.0.1:8080/
./cluster-shared-order-splitter -addr 127.0.0.1:8137 -data ~/cluster.json
go test ./...
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-addr` | `127.0.0.1:8080` | Listen address; loopback only by default |
| `-data` | `./cluster-shared-order-splitter-data.json` | The local data file |

On an empty register, the Orders tab offers to load a worked example (four weavers, a 60-saree order).

Data lives in one JSON file, written atomically with owner-only permissions. The interface is embedded in the binary. The tool makes no outbound network call.

Layout: `main.go` (flags), `server.go` (JSON API + embedded `web/`), `store.go` (atomic JSON file), `internal/cluster/` (pure logic: `split.go`, `track.go`, `money.go`, `identifiers.go`, `csv.go`, with tests), `docs/` (the Pages explainer).

## Scope and accuracy

This is a planning and record-keeping aid, not tax or legal advice. It does **not**:

- issue GST invoices, e-way bills or Philippine official receipts, or file any return;
- compute TDS, withholding tax or reverse-charge liability — the member tax rate is a single number you set, starting at 0;
- confirm that a GSTIN, TIN or Udyam number is registered or active (shape and check character only);
- track yarn or raw-material issue and wastage;
- schedule members' queues by due date: all open work is assumed to come before a new order (a known simplification, flagged in the code);
- encode any cooperative retention percentage — that is for your bylaws.

Choices made for this build: grades are a three-step scale of the cluster's own judgement; the QC/packing buffer defaults to 7 days (a convention, editable); a member's capacity is one figure in pieces per week for a "typical" order, so for orders of very different complexity adjust capacities or lots by hand. Rounding of tax is half away from zero to the paisa/centavo.

MIT licensed.
