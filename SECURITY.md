# Security Policy

## Reporting a Vulnerability

PlanFi is a local-first financial planning engine that parses external statement files (CSV, OFX/QFX), stores household financial records in SQLite or PostgreSQL, and runs offline calculations. We take security, privacy, and numerical integrity seriously.

**Please do not report security vulnerabilities through public GitHub issues.**

Instead, report vulnerabilities privately via **GitHub Private Vulnerability Reporting** on this repository (`Security` → `Advisories` → `Report a vulnerability`).

Please include:

- A clear description of the vulnerability and its potential impact.
- Minimal reproduction steps or a synthetic test fixture (never include real personal financial statements, account numbers, or household databases).
- The affected `planfi` version (`planfi version`) or commit SHA.

## Scope

Security reports are especially welcome for:

- Statement or feed parser vulnerabilities (OFX/QFX XML, CSV, JSON receipts, quote feeds) such as memory exhaustion, entity expansion, or crafted input panics.
- Storage and backup boundaries (file permissions, SQLite/PostgreSQL tenant isolation, credential handling, or backup/restore integrity).
- HTML report generation XSS or script injection (`--html` outputs).
- Credential or sensitive household path leakage in logs, errors, or receipts.

## Disclosure Process

We aim to acknowledge reports within 72 hours, validate and fix confirmed vulnerabilities promptly, and publish a release note once a fix is available.
