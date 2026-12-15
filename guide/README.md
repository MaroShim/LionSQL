# LionSQL Official Application Integration Guides (`guide/`)

> - **Document Version**: v1.3.0
> - **Initial Created**: 2026-11-02
> - **Last Updated**: 2026-12-15
> - **Target Release**: LionSQL v0.93.0+
> - **Verified Services**: 20 Enterprise Open-Source Applications
> - **한국어 문서**: [`guide/README.ko.md`](README.ko.md)

This directory contains official step-by-step deployment, migration, and operational guides for running popular open-source applications and enterprise services directly on **LionSQL** with zero source code modifications.

> [!TIP]
> **Integration Principles (Strict Default & Tolerant Bootstrap)**:
> 1. **Standard Applications (Default)**: Applications adhering to ANSI/PostgreSQL standards deploy seamlessly using pure default commands (`lionsql start`) without extra flags.
> 2. **Irregular DDL Applications**: For applications with non-standard migrations (e.g., dropping non-existent objects), document enabling tolerant mode dynamically via `./bin/lionsql set tolerant_ddl on` during initial bootstrap and restoring it to `off` post-migration (LionSQL automatically defaults to strict mode on reboot).

---

## Verified Application Matrix (20 Services)

> [!NOTE]
> **Dual Storage Engine 100% Verification**:
> All enterprise open-source applications below have been thoroughly verified with 100% integrity across DDL migrations, transactions, and complex CRUD workflows on both of LionSQL's primary storage engines: **In-Memory OCC (`compact`)** and **WiredTiger B+Tree (`wiredtiger`)**.

| Application | Category | Language / ORM | Wire Protocol(s) | Verified Storage Engines | English Guide | Korean Guide |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Gitea** | DevOps / Git Hosting | Go + XORM | PGWire (`:5433`, Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`GITEA_INTEGRATION_GUIDE.md`](GITEA_INTEGRATION_GUIDE.md) | [`GITEA_INTEGRATION_GUIDE.ko.md`](GITEA_INTEGRATION_GUIDE.ko.md) |
| **Grafana** | Observability & Dashboards | Go + XORM / SQL Plugins | PGWire (`:5433`, Meta/Query Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`GRAFANA_INTEGRATION_GUIDE.md`](GRAFANA_INTEGRATION_GUIDE.md) | [`GRAFANA_INTEGRATION_GUIDE.ko.md`](GRAFANA_INTEGRATION_GUIDE.ko.md) |
| **GoCD** | Enterprise CI/CD Server | Java + Hibernate + Liquibase | PGWire (`:5433`, Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`GOCD_INTEGRATION_GUIDE.md`](GOCD_INTEGRATION_GUIDE.md) | [`GOCD_INTEGRATION_GUIDE.ko.md`](GOCD_INTEGRATION_GUIDE.ko.md) |
| **Wiki.js** | Enterprise Wiki & Documentation | Node.js + Knex / Drizzle | PGWire (`:5433`, Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`WIKIJS_INTEGRATION_GUIDE.md`](WIKIJS_INTEGRATION_GUIDE.md) | [`WIKIJS_INTEGRATION_GUIDE.ko.md`](WIKIJS_INTEGRATION_GUIDE.ko.md) |
| **Metabase** | BI & Analytics | Clojure/JVM + JDBC | PGWire (`:5433`, Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`METABASE_INTEGRATION_GUIDE.md`](METABASE_INTEGRATION_GUIDE.md) | [`METABASE_INTEGRATION_GUIDE.ko.md`](METABASE_INTEGRATION_GUIDE.ko.md) |
| **DuckDB** | High-Performance Embedded OLAP / HTAP | C++ / Python / CLI | PGWire (`:5433`, Recommended) & REST CDC (`:8090`) | Compact & WiredTiger | [`DUCKDB_INTEGRATION_GUIDE.md`](DUCKDB_INTEGRATION_GUIDE.md) | [`DUCKDB_INTEGRATION_GUIDE.ko.md`](DUCKDB_INTEGRATION_GUIDE.ko.md) |
| **Vaultwarden** | Password Manager (Bitwarden) | Rust + Diesel ORM | PGWire (`:5433`) | Compact & WiredTiger | [`VAULTWARDEN_INTEGRATION_GUIDE.md`](VAULTWARDEN_INTEGRATION_GUIDE.md) | [`VAULTWARDEN_INTEGRATION_GUIDE.ko.md`](VAULTWARDEN_INTEGRATION_GUIDE.ko.md) |
| **Casdoor** | IAM / OIDC SSO | Go + XORM + Casbin | PGWire (`:5433`, Recommended) & TDS (`:1433`) | Compact & WiredTiger | [`CASDOOR_INTEGRATION_GUIDE.md`](CASDOOR_INTEGRATION_GUIDE.md) | [`CASDOOR_INTEGRATION_GUIDE.ko.md`](CASDOOR_INTEGRATION_GUIDE.ko.md) |
| **Umami** | Web Analytics | Node.js / Next.js + Prisma | PGWire (`:5433`) | Compact & WiredTiger | [`UMAMI_INTEGRATION_GUIDE.md`](UMAMI_INTEGRATION_GUIDE.md) | [`UMAMI_INTEGRATION_GUIDE.ko.md`](UMAMI_INTEGRATION_GUIDE.ko.md) |
| **Apache Answer** | Q&A Knowledge Base | Go + XORM | PGWire (`:5433`) | Compact & WiredTiger | [`ANSWER_INTEGRATION_GUIDE.md`](ANSWER_INTEGRATION_GUIDE.md) | [`ANSWER_INTEGRATION_GUIDE.ko.md`](ANSWER_INTEGRATION_GUIDE.ko.md) |
| **Woodpecker CI** | CI/CD Pipeline Engine | Go + XORM | PGWire (`:5433`) | Compact & WiredTiger | [`WOODPECKER_INTEGRATION_GUIDE.md`](WOODPECKER_INTEGRATION_GUIDE.md) | [`WOODPECKER_INTEGRATION_GUIDE.ko.md`](WOODPECKER_INTEGRATION_GUIDE.ko.md) |
| **Vikunja** | Project & Kanban Management | Go + XORM | PGWire (`:5433`) | Compact & WiredTiger | [`VIKUNJA_INTEGRATION_GUIDE.md`](VIKUNJA_INTEGRATION_GUIDE.md) | [`VIKUNJA_INTEGRATION_GUIDE.ko.md`](VIKUNJA_INTEGRATION_GUIDE.ko.md) |
| **IOTA-SDK ERP** | Enterprise ERP Framework | Go + `pgx/v5` + `goose` | PGWire (`:5433`) | Compact & WiredTiger | [`IOTA_ERP_INTEGRATION_GUIDE.md`](IOTA_ERP_INTEGRATION_GUIDE.md) | [`IOTA_ERP_INTEGRATION_GUIDE.ko.md`](IOTA_ERP_INTEGRATION_GUIDE.ko.md) |
| **Redmine** | Project & Issue Tracking | Ruby on Rails 8 + ActiveRecord (`pg`) | PGWire (`:5433`) | Compact & WiredTiger | [`REDMINE_INTEGRATION_GUIDE.md`](REDMINE_INTEGRATION_GUIDE.md) | [`REDMINE_INTEGRATION_GUIDE.ko.md`](REDMINE_INTEGRATION_GUIDE.ko.md) |
| **Outline** | Team Wiki & Knowledge Base | Node.js / TypeScript + Sequelize | PGWire (`:5433`) | Compact & WiredTiger | [`OUTLINE_INTEGRATION_GUIDE.md`](OUTLINE_INTEGRATION_GUIDE.md) | [`OUTLINE_INTEGRATION_GUIDE.ko.md`](OUTLINE_INTEGRATION_GUIDE.ko.md) |
| **Plane** | Project & Issue Management | Python / Django ORM | PGWire (`:5433`) | Compact & WiredTiger | [`PLANE_INTEGRATION_GUIDE.md`](PLANE_INTEGRATION_GUIDE.md) | [`PLANE_INTEGRATION_GUIDE.ko.md`](PLANE_INTEGRATION_GUIDE.ko.md) |
| **Docmost** | Collaborative Wiki & Documentation | Node.js / TypeScript + Kysely | PGWire (`:5433`) | Compact & WiredTiger | [`DOCMOST_INTEGRATION_GUIDE.md`](DOCMOST_INTEGRATION_GUIDE.md) | [`DOCMOST_INTEGRATION_GUIDE.ko.md`](DOCMOST_INTEGRATION_GUIDE.ko.md) |
| **n8n** | Workflow Automation | Node.js + TypeORM | PGWire (`:5433`) | Compact & WiredTiger | [`N8N_INTEGRATION_GUIDE.md`](N8N_INTEGRATION_GUIDE.md) | [`N8N_INTEGRATION_GUIDE.ko.md`](N8N_INTEGRATION_GUIDE.ko.md) |
| **Directus** | Headless CMS & Data Platform | Node.js + Knex / `@directus/schema` | PGWire (`:5433`) & TDS (`:1433`) | Compact (Live E2E) & WiredTiger | [`DIRECTUS_INTEGRATION_GUIDE.md`](DIRECTUS_INTEGRATION_GUIDE.md) | [`DIRECTUS_INTEGRATION_GUIDE.ko.md`](DIRECTUS_INTEGRATION_GUIDE.ko.md) |
| **SSMS** | Official Database Management GUI | Microsoft Windows Desktop | TDS (`:1433`) | Compact & WiredTiger | [`SSMS_INTEGRATION_GUIDE.md`](SSMS_INTEGRATION_GUIDE.md) | [`SSMS_INTEGRATION_GUIDE.ko.md`](SSMS_INTEGRATION_GUIDE.ko.md) |

---

## Related Documentation
- **Core Documentation & Architecture**: [`doc/README.md`](../doc/README.md)
- **GUI & CLI Client Tool Connections (DBeaver, SSMS, Beekeeper, psql, sqlcmd)**: [`doc/CLIENT_TOOL_INTEGRATION.md`](../doc/CLIENT_TOOL_INTEGRATION.md)
- **Engineering Verification Reports**: [`notes/README.md`](../notes/README.md)
