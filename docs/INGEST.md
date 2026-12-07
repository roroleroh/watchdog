# Watchdog Ingest Guide

This guide is for the APK team and any device (tablet, printer, etc.) that
needs to report its own status to Watchdog.

## Overview

Devices POST to `/api/v1/ingest/{slug}` with an `ingest`-scoped API key.
The slug is the target's unique identifier in Watchdog.

## Setup

1. Create a heartbeat target in Watchdog (ask the ops team or use the API):
   ```
   POST /api/v1/targets
   {
     "slug": "tablet-lyon-1",
     "name": "Tablet Lyon 1",
     "owner_id": 2,
     "type": "heartbeat",
     "config": { "expected_interval_s": 60, "grace_s": 30 },
     "tags": ["critical", "site:lyon"]
   }
   ```

2. Create an ingest API key bound to that target:
   ```
   POST /api/v1/api-keys
   {
     "name": "tablet-lyon-1",
     "scope": "ingest",
     "target_id": <target_id>
   }
   ```
   The raw key is returned once — save it securely.

## Minimal ping (curl)

```bash
# Simple GET ping (for dumb devices)
curl "https://watchdog-api.ares-studio.net/api/v1/ingest/tablet-lyon-1?token=YOUR_KEY"

# Full POST with metrics
curl -X POST "https://watchdog-api.ares-studio.net/api/v1/ingest/tablet-lyon-1" \
  -H "Authorization: Bearer YOUR_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "status": "up",
    "metrics": { "battery": 81, "wifi_rssi": -61 },
    "info": { "app_version": "2.3.1" }
  }'
```

## Reporting printer status

A tablet can report printer state via the `components` field.
Unknown component slugs are auto-created as `heartbeat_component` targets.

```bash
curl -X POST "https://watchdog-api.ares-studio.net/api/v1/ingest/tablet-lyon-1" \
  -H "Authorization: Bearer YOUR_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "status": "up",
    "metrics": { "battery": 75, "wifi_rssi": -55 },
    "info": { "app_version": "2.4.0" },
    "components": {
      "printer-kitchen": {
        "status": "down",
        "metrics": { "paper": 0 },
        "info": { "error": "paper_out" }
      },
      "printer-cashier": {
        "status": "up",
        "metrics": { "paper": 100 }
      }
    }
  }'
```

## Body schema

All fields are optional. Missing fields are ignored.

```json
{
  "status": "up | down | degraded",
  "metrics": { "<name>": <float>, ... },
  "info": { "<key>": <any>, ... },
  "components": {
    "<component-slug>": {
      "status": "up | down | degraded",
      "metrics": { "<name>": <float>, ... },
      "info": { "<key>": <any>, ... }
    }
  }
}
```

Body size limit: 64 KB.
Rate limit: 1 request per 2 seconds per key.

## Kotlin (OkHttp + WorkManager) example

> **Interval:** Android's WorkManager runs periodic work **at most every 15 minutes**
> (shorter intervals are silently raised to 15 min). With the worker below, create the
> target with `"expected_interval_s": 900, "grace_s": 300`. If you need a 60 s heartbeat,
> call the same request from a loop in a foreground service (or while the app is in the
> foreground) instead of WorkManager.

Add to `build.gradle.kts`:
```kotlin
implementation("com.squareup.okhttp3:okhttp:4.12.0")
implementation("androidx.work:work-runtime-ktx:2.9.1")
```

### HeartbeatWorker.kt

```kotlin
package net.ares_studio.watchdog

import android.content.Context
import androidx.work.*
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.util.concurrent.TimeUnit

class HeartbeatWorker(ctx: Context, params: WorkerParameters) : Worker(ctx, params) {

    companion object {
        private const val API_BASE = "https://watchdog-api.ares-studio.net/api/v1/ingest"
        private const val DEVICE_SLUG = "tablet-lyon-1"       // set per device
        private const val INGEST_TOKEN = BuildConfig.WATCHDOG_TOKEN  // from BuildConfig

        /** Schedule a periodic heartbeat (WorkManager minimum: 15 minutes). */
        fun schedule(context: Context) {
            val request = PeriodicWorkRequestBuilder<HeartbeatWorker>(15, TimeUnit.MINUTES)
                .setConstraints(
                    Constraints.Builder()
                        .setRequiredNetworkType(NetworkType.CONNECTED)
                        .build()
                )
                .build()
            WorkManager.getInstance(context)
                .enqueueUniquePeriodicWork(
                    "watchdog-heartbeat",
                    ExistingPeriodicWorkPolicy.KEEP,
                    request
                )
        }
    }

    override fun doWork(): Result {
        val battery = getBatteryPct()
        val rssi = getWifiRssi()
        val printerStatus = getPrinterStatus()

        val body = JSONObject().apply {
            put("status", "up")
            put("metrics", JSONObject().apply {
                battery?.let { put("battery", it) }
                rssi?.let { put("wifi_rssi", it) }
            })
            put("info", JSONObject().apply {
                put("app_version", BuildConfig.VERSION_NAME)
            })
            put("components", JSONObject().apply {
                put("printer-kitchen", JSONObject().apply {
                    put("status", if (printerStatus.paperOk) "up" else "down")
                    put("metrics", JSONObject().apply { put("paper", if (printerStatus.paperOk) 100 else 0) })
                    put("info", JSONObject().apply { put("error", printerStatus.errorMsg ?: "") })
                })
            })
        }

        return try {
            val client = OkHttpClient.Builder()
                .connectTimeout(10, TimeUnit.SECONDS)
                .readTimeout(10, TimeUnit.SECONDS)
                .build()

            val request = Request.Builder()
                .url("$API_BASE/$DEVICE_SLUG")
                .addHeader("Authorization", "Bearer $INGEST_TOKEN")
                .post(body.toString().toRequestBody("application/json".toMediaType()))
                .build()

            val response = client.newCall(request).execute()
            if (response.isSuccessful) Result.success() else Result.retry()
        } catch (e: Exception) {
            Result.retry()
        }
    }

    private fun getBatteryPct(): Double? {
        // Implement using BatteryManager
        return null
    }

    private fun getWifiRssi(): Double? {
        // Implement using WifiManager
        return null
    }

    data class PrinterStatus(val paperOk: Boolean, val errorMsg: String?)
    private fun getPrinterStatus(): PrinterStatus = PrinterStatus(true, null)
}
```

### Application startup (in Application.onCreate or MainActivity.onCreate):

```kotlin
HeartbeatWorker.schedule(applicationContext)
```

### BuildConfig token (add to local.properties or CI secrets):

```
WATCHDOG_TOKEN=your-ingest-key-here
```

Then in `build.gradle.kts` (inside `android { defaultConfig { ... } }`, with
`buildFeatures { buildConfig = true }`):
```kotlin
buildConfigField("String", "WATCHDOG_TOKEN", "\"${project.findProperty("WATCHDOG_TOKEN") ?: ""}\"")
```

## Missed heartbeat behaviour

If Watchdog does not receive a report within `expected_interval_s + grace_s`:
- The heartbeat target transitions to `down`
- A `heartbeat_missed` incident is opened
- If the target has the `critical` tag, a notification is sent via ntfy
- Component targets become `unknown` (not `down`) and their alerts are suppressed
  until the parent heartbeat is restored

## Ingest security

The ingest endpoint enforces the following rules:

1. **Type check** — the API key must be bound to a target of type `heartbeat`
   (or `heartbeat_component`). Sending to any other target type returns 403.

2. **Component validation** — component slugs named in the `components` field
   must either not exist yet, or exist as a `heartbeat_component` target owned
   by the same owner as the parent. Attempting to ingest to a slug that belongs
   to a different owner or type returns 409.

3. **Rate limiting** — each API key is limited to **1 request per 2 seconds**
   with a burst capacity of 5. Exceeding this returns 429 `Too Many Requests`.
   Devices should back off and retry after the interval.

