# WI-20261222 CPO downloads and GST paperwork

- Status: In progress. Owner: Anubhab (built by a Claude thread). Started 2026-12-22.
- Development-plan reference: CPO administration (analytics, reports), Charging (invoices).
- Slice 1, small fixes: one record that fails (`workerobs.Item`) no longer makes its worker unhealthy; the worker entry counts `failing_items`, and the attention list gains `PAPER_NOT_MADE` and `PAPER_FILE_FAILED`. An invoice, booking invoice or debit note whose PDF failed 8 times is tried once a day and emailed when it works. Every time in a van booking answer (customer, Driver, office) is UTC.
- Owner decisions (2026-12-22): staff name the charge or van booking for `CHARGE_REFUND` and `BILLING_MISTAKE`, and only those get GST paper (a credit note, or a debit note when money is taken); refunds of one bill never exceed what was paid for it; earlier refunds get no paper; after 30 November following the financial year the money still goes back, without a credit note; a "Download reports" permission for Owner and Admin; at most 366 days and 200,000 rows a file, Indian time; one download route; no service code (SAC) anywhere until the owner asks for it.
- Non-goals: CPO route code (the CPO API branch wires the download and the credit note files); a GST portal upload file; the customer's address on GST paper.
