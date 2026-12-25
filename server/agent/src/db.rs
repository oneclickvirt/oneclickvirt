use crate::error::ApiError;
use rusqlite::{Connection, params};

pub const AUTO_CLEANUP_SECONDS: i64 = 30 * 24 * 60 * 60;
pub const RESOURCE_RETENTION_SECONDS: i64 = 24 * 60 * 60; // 24 hours

// SQLite INTEGER is signed 64-bit. Keep unsigned traffic counters in memory
// and convert only at the database boundary for rusqlite 0.44.
pub(crate) fn sqlite_i64(value: u64) -> i64 {
    value.min(i64::MAX as u64) as i64
}

pub(crate) fn sqlite_u64(value: i64) -> u64 {
    value.max(0) as u64
}

pub fn init_db(conn: &Connection) -> Result<(), ApiError> {
    conn.execute("PRAGMA foreign_keys = ON", [])
        .map_err(|e| ApiError::internal(format!("sqlite pragma error: {e}")))?;

    conn.execute_batch(
        r#"
        CREATE TABLE IF NOT EXISTS monitors (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            interfaces TEXT NOT NULL,
            total_bytes INTEGER NOT NULL DEFAULT 0,
            total_bytes_in INTEGER NOT NULL DEFAULT 0,
            total_bytes_out INTEGER NOT NULL DEFAULT 0,
            provider_kind TEXT,
            instance_name TEXT,
            inner_ip TEXT,
            bindings TEXT NOT NULL DEFAULT '[]',
            updated_at INTEGER NOT NULL
        );

        CREATE TABLE IF NOT EXISTS interface_states (
            monitor_id INTEGER NOT NULL,
            interface TEXT NOT NULL,
            last_counter INTEGER NOT NULL DEFAULT 0,
            last_counter_in INTEGER NOT NULL DEFAULT 0,
            last_counter_out INTEGER NOT NULL DEFAULT 0,
            PRIMARY KEY (monitor_id, interface),
            FOREIGN KEY(monitor_id) REFERENCES monitors(id) ON DELETE CASCADE
        );

        CREATE TABLE IF NOT EXISTS resource_metrics (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            monitor_id INTEGER NOT NULL,
            timestamp INTEGER NOT NULL,
            cpu_percent REAL NOT NULL DEFAULT 0.0,
            memory_used INTEGER NOT NULL DEFAULT 0,
            memory_total INTEGER NOT NULL DEFAULT 0,
            disk_used INTEGER NOT NULL DEFAULT 0,
            disk_total INTEGER NOT NULL DEFAULT 0,
            FOREIGN KEY(monitor_id) REFERENCES monitors(id) ON DELETE CASCADE
        );

        CREATE INDEX IF NOT EXISTS idx_resource_metrics_monitor_ts
            ON resource_metrics(monitor_id, timestamp);

        CREATE TABLE IF NOT EXISTS domain_proxies (
            domain TEXT PRIMARY KEY NOT NULL,
            internal_ip TEXT NOT NULL,
            internal_port INTEGER NOT NULL,
            protocol TEXT NOT NULL DEFAULT 'http',
            enable_ssl INTEGER NOT NULL DEFAULT 0,
            ssl_cert TEXT NOT NULL DEFAULT '',
            ssl_key TEXT NOT NULL DEFAULT '',
            created_at INTEGER NOT NULL
        );
        "#,
    )
    .map_err(|e| ApiError::internal(format!("sqlite table init error: {e}")))?;

    ensure_column(
        conn,
        "monitors",
        "bindings",
        "ALTER TABLE monitors ADD COLUMN bindings TEXT NOT NULL DEFAULT '[]'",
    )?;

    // Egress desired-state tables are independent from traffic-monitor data
    // and are initialized in one bounded batch during agent startup.
    crate::egress::init_db(conn)?;

    Ok(())
}

fn ensure_column(
    conn: &Connection,
    table: &str,
    column: &str,
    alter_sql: &str,
) -> Result<(), ApiError> {
    let mut stmt = conn
        .prepare(&format!("PRAGMA table_info({table})"))
        .map_err(|e| ApiError::internal(format!("prepare {table} schema query error: {e}")))?;
    let rows = stmt
        .query_map([], |row| row.get::<_, String>(1))
        .map_err(|e| ApiError::internal(format!("query {table} schema error: {e}")))?;
    for row in rows {
        if row.map_err(|e| ApiError::internal(format!("read {table} schema row error: {e}")))?
            == column
        {
            return Ok(());
        }
    }
    conn.execute(alter_sql, [])
        .map_err(|e| ApiError::internal(format!("add {table}.{column} error: {e}")))?;
    Ok(())
}

pub fn now_ts() -> i64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

pub fn cleanup_stale_monitors(conn: &Connection, max_age_seconds: i64) -> Result<usize, ApiError> {
    if max_age_seconds <= 0 {
        return Err(ApiError::bad_request("max age must be greater than 0"));
    }

    let threshold = now_ts().saturating_sub(max_age_seconds);
    conn.execute(
        "DELETE FROM monitors WHERE updated_at < ?1",
        params![threshold],
    )
    .map_err(|e| ApiError::internal(format!("cleanup stale monitors error: {e}")))
}

pub fn cleanup_old_resource_metrics(conn: &Connection) -> Result<usize, ApiError> {
    let threshold = now_ts().saturating_sub(RESOURCE_RETENTION_SECONDS);
    conn.execute(
        "DELETE FROM resource_metrics WHERE timestamp < ?1",
        params![threshold],
    )
    .map_err(|e| ApiError::internal(format!("cleanup old resource metrics error: {e}")))
}
