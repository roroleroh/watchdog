/**
 * Mock fixture data for MOCK=1 mode.
 * Uses entirely fictional infrastructure: example.com / example.net domains,
 * 192.0.2.x / 198.51.100.x TEST-NET addresses (RFC 5737), made-up company names.
 */
import type {
	Owner,
	Target,
	TreeOwnerGroup,
	Incident,
	Summary,
	MetricRow,
	UptimeWindow,
	DailyUptime,
	TargetStats
} from '../types.js';

// ---- Owners ----------------------------------------------------------------

export const mockOwners: Owner[] = [
	{
		id: 1,
		slug: 'acme',
		name: 'Acme Ops (internal)',
		kind: 'internal',
		meta: {},
		created_at: '2024-01-01T00:00:00Z',
		updated_at: '2024-01-01T00:00:00Z'
	},
	{
		id: 2,
		slug: 'foxtrot',
		name: 'Foxtrot Media',
		kind: 'customer',
		meta: {},
		created_at: '2024-02-01T00:00:00Z',
		updated_at: '2024-02-01T00:00:00Z'
	},
	{
		id: 3,
		slug: 'novex',
		name: 'Novex Systems',
		kind: 'customer',
		meta: {},
		created_at: '2024-03-01T00:00:00Z',
		updated_at: '2024-03-01T00:00:00Z'
	},
	{
		id: 4,
		slug: 'trattoria',
		name: 'Trattoria Demo',
		kind: 'customer',
		// Open every day 11:00–23:00 except Mondays (drives the "closed" state).
		meta: {
			hours: {
				tz: 'Europe/Brussels',
				tue: '11:00-23:00',
				wed: '11:00-23:00',
				thu: '11:00-23:00',
				fri: '11:00-23:30',
				sat: '11:00-23:30',
				sun: '11:00-22:00'
			}
		},
		created_at: '2024-04-01T00:00:00Z',
		updated_at: '2024-04-01T00:00:00Z'
	}
];

// ---- Targets ---------------------------------------------------------------

const now = new Date();
function ago(secs: number): string {
	return new Date(now.getTime() - secs * 1000).toISOString();
}

export const mockTargets: Target[] = [
	// Acme internal
	{
		id: 1,
		slug: 'acme-main-vps',
		name: 'Acme Main VPS',
		owner_id: 1,
		type: 'ping',
		tags: ['critical', 'infra:vps', 'host:main'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '192.0.2.1', count: 5 },
		state: 'up',
		state_since: ago(86400 * 30),
		last_check_at: ago(15),
		last_result: {
			status: 'up',
			latency_ms: 4.2,
			metrics: { rtt_avg_ms: 4.2, rtt_min_ms: 3.8, rtt_max_ms: 4.9, jitter_ms: 0.3, loss_pct: 0 },
			info: { ip: '192.0.2.1' },
			checked_at: ago(15)
		},
		info: { ip: '192.0.2.1' },
		created_at: ago(86400 * 60),
		updated_at: ago(15)
	},
	{
		id: 2,
		slug: 'acme-main-ssh',
		name: 'Main VPS SSH',
		owner_id: 1,
		parent_id: 1,
		type: 'tcp',
		tags: ['critical', 'host:main'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '192.0.2.1', port: 22 },
		state: 'up',
		state_since: ago(86400 * 30),
		last_check_at: ago(14),
		last_result: {
			status: 'up',
			latency_ms: 5.3,
			metrics: { connect_ms: 5, dns_ms: 0, latency_ms: 5 },
			info: { ip: '192.0.2.1' },
			checked_at: ago(14)
		},
		info: { ip: '192.0.2.1' },
		created_at: ago(86400 * 60),
		updated_at: ago(14)
	},
	{
		id: 3,
		slug: 'acme-main-https',
		name: 'Main VPS HTTPS',
		owner_id: 1,
		parent_id: 1,
		type: 'tcp',
		tags: ['critical', 'host:main'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '192.0.2.1', port: 443 },
		state: 'up',
		state_since: ago(86400 * 30),
		last_check_at: ago(13),
		last_result: {
			status: 'up',
			latency_ms: 3.1,
			metrics: { connect_ms: 3, dns_ms: 0, latency_ms: 3 },
			info: { ip: '192.0.2.1' },
			checked_at: ago(13)
		},
		info: { ip: '192.0.2.1' },
		created_at: ago(86400 * 60),
		updated_at: ago(13)
	},
	{
		id: 4,
		slug: 'acme-secondary-vps',
		name: 'Acme Secondary VPS',
		owner_id: 1,
		type: 'ping',
		tags: ['infra:vps', 'host:secondary'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '192.0.2.2', count: 5 },
		state: 'down',
		state_since: ago(300),
		last_check_at: ago(20),
		last_result: {
			status: 'down',
			latency_ms: 0,
			metrics: { rtt_avg_ms: 0, loss_pct: 100 },
			error: 'request timeout after 10s',
			info: { ip: '192.0.2.2' },
			checked_at: ago(20)
		},
		info: { ip: '192.0.2.2' },
		created_at: ago(86400 * 60),
		updated_at: ago(20)
	},
	{
		id: 5,
		slug: 'acme-db-backup',
		name: 'DB Backup VPS',
		owner_id: 1,
		parent_id: 4,
		type: 'ping',
		tags: ['host:secondary'],
		interval_s: 120,
		timeout_s: 10,
		fail_threshold: 3,
		recover_threshold: 2,
		enabled: true,
		config: { host: '192.0.2.3', count: 3 },
		state: 'down',
		state_since: ago(290),
		last_check_at: ago(25),
		last_result: {
			status: 'down',
			latency_ms: 0,
			metrics: { rtt_avg_ms: 0, loss_pct: 100 },
			error: 'request timeout',
			info: { ip: '192.0.2.3' },
			checked_at: ago(25)
		},
		info: { ip: '192.0.2.3' },
		created_at: ago(86400 * 60),
		updated_at: ago(25)
	},
	{
		id: 6,
		slug: 'acme-website',
		name: 'acme-example.com',
		owner_id: 1,
		type: 'http',
		tags: ['critical', 'web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://acme-example.com', keyword: 'Welcome' },
		state: 'up',
		state_since: ago(86400 * 25),
		last_check_at: ago(30),
		last_result: {
			status: 'up',
			latency_ms: 87,
			metrics: { latency_ms: 87, ttfb_ms: 65, status_code: 200 },
			info: { tls_days_left: 60 },
			checked_at: ago(30)
		},
		info: { tls_days_left: 60 },
		created_at: ago(86400 * 60),
		updated_at: ago(30)
	},
	{
		id: 7,
		slug: 'acme-api',
		name: 'api.acme-example.com',
		owner_id: 1,
		type: 'http',
		tags: ['critical', 'web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://api.acme-example.com/health', keyword: 'ok' },
		state: 'up',
		state_since: ago(86400 * 20),
		last_check_at: ago(28),
		last_result: {
			status: 'up',
			latency_ms: 42,
			metrics: { latency_ms: 42, ttfb_ms: 38, status_code: 200 },
			info: { tls_days_left: 11 },
			checked_at: ago(28)
		},
		info: { tls_days_left: 11 },
		created_at: ago(86400 * 60),
		updated_at: ago(28)
	},
	{
		id: 8,
		slug: 'acme-mail',
		name: 'mail.acme-example.com SMTP',
		owner_id: 1,
		type: 'tcp',
		tags: ['email'],
		interval_s: 120,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: 'mail.acme-example.com', port: 25 },
		state: 'up',
		state_since: ago(86400 * 15),
		last_check_at: ago(90),
		last_result: {
			status: 'up',
			latency_ms: 12,
			metrics: { connect_ms: 12, dns_ms: 2, latency_ms: 14 },
			info: {},
			checked_at: ago(90)
		},
		info: {},
		created_at: ago(86400 * 60),
		updated_at: ago(90)
	},
	{
		id: 9,
		slug: 'acme-heartbeat-cron',
		name: 'Nightly backup cron',
		owner_id: 1,
		type: 'heartbeat',
		tags: ['cron'],
		interval_s: 86400,
		timeout_s: 300,
		fail_threshold: 1,
		recover_threshold: 1,
		enabled: true,
		config: { grace_s: 300 },
		state: 'up',
		state_since: ago(86400 * 10),
		last_check_at: ago(3600 * 6),
		last_result: {
			status: 'up',
			latency_ms: 0,
			metrics: {},
			info: {},
			checked_at: ago(3600 * 6)
		},
		info: {},
		created_at: ago(86400 * 60),
		updated_at: ago(3600 * 6)
	},

	// Foxtrot Media (customer)
	{
		id: 10,
		slug: 'foxtrot-web',
		name: 'foxtrotmedia.example.com',
		owner_id: 2,
		type: 'http',
		tags: ['critical', 'web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://foxtrotmedia.example.com', keyword: '' },
		state: 'up',
		state_since: ago(86400 * 40),
		last_check_at: ago(45),
		last_result: {
			status: 'up',
			latency_ms: 134,
			metrics: { latency_ms: 134, ttfb_ms: 112, status_code: 200 },
			info: { tls_days_left: 2 },
			checked_at: ago(45)
		},
		info: { tls_days_left: 2 },
		created_at: ago(86400 * 60),
		updated_at: ago(45)
	},
	{
		id: 11,
		slug: 'foxtrot-cdn',
		name: 'CDN edge (EU)',
		owner_id: 2,
		type: 'http',
		tags: ['web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://cdn-eu.foxtrotmedia.example.com/ping', keyword: 'pong' },
		state: 'up',
		state_since: ago(86400 * 35),
		last_check_at: ago(55),
		last_result: {
			status: 'up',
			latency_ms: 28,
			metrics: { latency_ms: 28, ttfb_ms: 22, status_code: 200 },
			info: { tls_days_left: 45 },
			checked_at: ago(55)
		},
		info: { tls_days_left: 45 },
		created_at: ago(86400 * 60),
		updated_at: ago(55)
	},
	{
		id: 12,
		slug: 'foxtrot-cdn-us',
		name: 'CDN edge (US)',
		owner_id: 2,
		type: 'http',
		tags: ['web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://cdn-us.foxtrotmedia.example.com/ping', keyword: 'pong' },
		state: 'up',
		state_since: ago(86400 * 35),
		last_check_at: ago(52),
		last_result: {
			status: 'up',
			latency_ms: 31,
			metrics: { latency_ms: 31, ttfb_ms: 25, status_code: 200 },
			info: { tls_days_left: 45 },
			checked_at: ago(52)
		},
		info: { tls_days_left: 45 },
		created_at: ago(86400 * 60),
		updated_at: ago(52)
	},
	{
		id: 13,
		slug: 'foxtrot-db',
		name: 'Database VPS',
		owner_id: 2,
		type: 'ping',
		tags: ['infra:vps'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '198.51.100.1', count: 5 },
		state: 'up',
		state_since: ago(86400 * 50),
		last_check_at: ago(60),
		last_result: {
			status: 'up',
			latency_ms: 2.1,
			metrics: { rtt_avg_ms: 2.1, jitter_ms: 0.1, loss_pct: 0 },
			info: { ip: '198.51.100.1' },
			checked_at: ago(60)
		},
		info: { ip: '198.51.100.1' },
		created_at: ago(86400 * 60),
		updated_at: ago(60)
	},
	{
		id: 14,
		slug: 'foxtrot-db-pg',
		name: 'PostgreSQL port',
		owner_id: 2,
		parent_id: 13,
		type: 'tcp',
		tags: [],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '198.51.100.1', port: 5432 },
		state: 'up',
		state_since: ago(86400 * 50),
		last_check_at: ago(58),
		last_result: {
			status: 'up',
			latency_ms: 1.5,
			metrics: { connect_ms: 1, dns_ms: 0, latency_ms: 1 },
			info: {},
			checked_at: ago(58)
		},
		info: {},
		created_at: ago(86400 * 60),
		updated_at: ago(58)
	},
	{
		id: 15,
		slug: 'foxtrot-cms',
		name: 'CMS (Strapi)',
		owner_id: 2,
		type: 'http',
		tags: ['web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://cms.foxtrotmedia.example.com/admin', keyword: '' },
		state: 'degraded',
		state_since: ago(1800),
		last_check_at: ago(55),
		last_result: {
			status: 'degraded',
			latency_ms: 4200,
			metrics: { latency_ms: 4200, ttfb_ms: 3800, status_code: 200 },
			info: { tls_days_left: 30 },
			checked_at: ago(55)
		},
		info: { tls_days_left: 30 },
		created_at: ago(86400 * 60),
		updated_at: ago(55)
	},
	{
		id: 16,
		slug: 'foxtrot-vps1',
		name: 'App VPS 1',
		owner_id: 2,
		type: 'ping',
		tags: ['infra:vps'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '198.51.100.2', count: 5 },
		state: 'up',
		state_since: ago(86400 * 20),
		last_check_at: ago(40),
		last_result: {
			status: 'up',
			latency_ms: 6.3,
			metrics: { rtt_avg_ms: 6.3, jitter_ms: 0.5, loss_pct: 0 },
			info: { ip: '198.51.100.2' },
			checked_at: ago(40)
		},
		info: { ip: '198.51.100.2' },
		created_at: ago(86400 * 60),
		updated_at: ago(40)
	},
	{
		id: 17,
		slug: 'foxtrot-vps2',
		name: 'App VPS 2',
		owner_id: 2,
		type: 'ping',
		tags: ['infra:vps'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '198.51.100.3', count: 5 },
		state: 'up',
		state_since: ago(86400 * 20),
		last_check_at: ago(42),
		last_result: {
			status: 'up',
			latency_ms: 5.8,
			metrics: { rtt_avg_ms: 5.8, jitter_ms: 0.4, loss_pct: 0 },
			info: { ip: '198.51.100.3' },
			checked_at: ago(42)
		},
		info: { ip: '198.51.100.3' },
		created_at: ago(86400 * 60),
		updated_at: ago(42)
	},

	// Novex Systems (customer)
	{
		id: 18,
		slug: 'novex-web',
		name: 'novexsystems.example.net',
		owner_id: 3,
		type: 'http',
		tags: ['critical', 'web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://novexsystems.example.net', keyword: '' },
		state: 'up',
		state_since: ago(86400 * 60),
		last_check_at: ago(35),
		last_result: {
			status: 'up',
			latency_ms: 220,
			metrics: { latency_ms: 220, ttfb_ms: 190, status_code: 200 },
			info: { tls_days_left: 75 },
			checked_at: ago(35)
		},
		info: { tls_days_left: 75 },
		created_at: ago(86400 * 90),
		updated_at: ago(35)
	},
	{
		id: 19,
		slug: 'novex-api',
		name: 'api.novexsystems.example.net',
		owner_id: 3,
		type: 'http',
		tags: ['critical', 'web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { url: 'https://api.novexsystems.example.net/health', keyword: 'ok' },
		state: 'up',
		state_since: ago(86400 * 55),
		last_check_at: ago(38),
		last_result: {
			status: 'up',
			latency_ms: 180,
			metrics: { latency_ms: 180, ttfb_ms: 160, status_code: 200 },
			info: { tls_days_left: 55 },
			checked_at: ago(38)
		},
		info: { tls_days_left: 55 },
		created_at: ago(86400 * 90),
		updated_at: ago(38)
	},
	{
		id: 20,
		slug: 'novex-vps',
		name: 'Novex Main VPS',
		owner_id: 3,
		type: 'ping',
		tags: ['infra:vps'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: true,
		config: { host: '192.0.2.10', count: 5 },
		state: 'up',
		state_since: ago(86400 * 60),
		last_check_at: ago(50),
		last_result: {
			status: 'up',
			latency_ms: 8.5,
			metrics: { rtt_avg_ms: 8.5, jitter_ms: 0.7, loss_pct: 0 },
			info: { ip: '192.0.2.10' },
			checked_at: ago(50)
		},
		info: { ip: '192.0.2.10' },
		created_at: ago(86400 * 90),
		updated_at: ago(50)
	},
	{
		id: 21,
		slug: 'novex-paused',
		name: 'Legacy Portal (paused)',
		owner_id: 3,
		type: 'http',
		tags: ['web'],
		interval_s: 60,
		timeout_s: 10,
		fail_threshold: 2,
		recover_threshold: 1,
		enabled: false,
		config: { url: 'https://legacy.novexsystems.example.net', keyword: '' },
		state: 'paused',
		state_since: ago(86400 * 5),
		last_check_at: ago(86400 * 5),
		last_result: {
			status: 'paused',
			latency_ms: 0,
			metrics: {},
			info: {},
			checked_at: ago(86400 * 5)
		},
		info: {},
		created_at: ago(86400 * 90),
		updated_at: ago(86400 * 5)
	},
	...mockTablets()
];

function mockTablets(): Target[] {
	const base = {
		owner_id: 4,
		interval_s: 0,
		timeout_s: 0,
		fail_threshold: 1,
		recover_threshold: 1,
		enabled: true,
		created_at: ago(86400 * 10),
		updated_at: ago(30)
	};
	const tablet = (
		id: number,
		slug: string,
		name: string,
		state: Target['state'],
		seen: number,
		metrics: Record<string, number>,
		info: Record<string, unknown>
	): Target => ({
		...base,
		id,
		slug,
		name,
		type: 'heartbeat',
		tags: ['tablet', 'apk'],
		config: { expected_interval_s: 900, grace_s: 300 },
		state,
		state_since: ago(seen),
		last_check_at: ago(seen),
		last_result: { status: state, latency_ms: 0, metrics, info, checked_at: ago(seen) }
	});
	const printer = (
		id: number,
		parent: number,
		slug: string,
		state: Target['state'],
		info: Record<string, unknown>
	): Target => ({
		...base,
		id,
		parent_id: parent,
		slug,
		name: slug,
		type: 'heartbeat_component',
		tags: ['tablet', 'apk'],
		config: {},
		state,
		state_since: ago(600),
		last_check_at: ago(60),
		last_result: {
			status: state,
			latency_ms: 0,
			metrics: { enabled: 1 },
			info,
			checked_at: ago(60)
		}
	});
	return [
		tablet(
			900,
			'tablet-centre',
			'Tablet Centre',
			'degraded',
			40,
			{
				battery: 100,
				charging: 1,
				wifi_rssi: -38,
				active_orders: 5,
				unprinted_orders: 1,
				orders_with_print_errors: 1,
				print_queue: 1,
				printers_failed: 1,
				bluetooth_printers_reachable: 0,
				bluetooth_bonded_printers: 1
			},
			{ app_version: '1.1.1', printer_state: 'offline', rustdesk_id: '123 456 789' }
		),
		printer(901, 900, 'tablet-centre-printer-35c3468a9aad', 'down', {
			error: 'bt_connect_failed',
			transport: 'bt'
		}),
		tablet(
			902,
			'tablet-gare',
			'Tablet Gare',
			'up',
			120,
			{
				battery: 64,
				charging: 0,
				wifi_rssi: -71,
				active_orders: 2,
				unprinted_orders: 0,
				print_queue: 0
			},
			{ app_version: '1.1.0', printer_state: 'ready' }
		),
		printer(903, 902, 'tablet-gare-printer-762afd2b9ad3', 'up', { transport: 'bt' }),
		tablet(904, 'tablet-port', 'Tablet Port', 'down', 3 * 3600, { battery: 12, charging: 0 }, {})
	];
}

// ---- Incidents -------------------------------------------------------------

export const mockIncidents: Incident[] = [
	{
		id: 1,
		target_id: 4,
		kind: 'down',
		severity: 'critical',
		opened_at: ago(300),
		message: 'No ping response after 10s timeout (100% packet loss)',
		notified: true,
		last_notified_at: ago(300)
	},
	{
		id: 2,
		target_id: 5,
		kind: 'down',
		severity: 'critical',
		opened_at: ago(290),
		message: 'No ping response after 10s timeout',
		notified: true,
		last_notified_at: ago(290)
	},
	{
		id: 3,
		target_id: 15,
		kind: 'metric',
		severity: 'warning',
		opened_at: ago(1800),
		message: 'latency_ms 4200 >= threshold 3000 for 10m',
		notified: false
	},
	// closed incidents
	{
		id: 4,
		target_id: 6,
		kind: 'down',
		severity: 'critical',
		opened_at: ago(86400 * 3 + 600),
		closed_at: ago(86400 * 3),
		ack_at: ago(86400 * 3 + 300),
		ack_by: 'admin',
		message: 'unexpected status 502: upstream error',
		notified: true,
		last_notified_at: ago(86400 * 3 + 600)
	},
	{
		id: 5,
		target_id: 18,
		kind: 'down',
		severity: 'critical',
		opened_at: ago(86400 * 7 + 1200),
		closed_at: ago(86400 * 7),
		message: 'context deadline exceeded (Client.Timeout exceeded while awaiting headers)',
		notified: true,
		last_notified_at: ago(86400 * 7 + 1200)
	}
];

// ---- Summary ---------------------------------------------------------------

export function mockSummary(): Summary {
	const counts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0 };
	for (const t of mockTargets) {
		if (t.state === 'up') counts.up++;
		else if (t.state === 'down') counts.down++;
		else if (t.state === 'degraded') counts.degraded++;
		else if (t.state === 'unknown') counts.unknown++;
		else if (t.state === 'paused') counts.paused++;
	}
	const byOwner: Record<
		string,
		{ total: number; up: number; down: number; degraded: number; unknown: number }
	> = {};
	for (const owner of mockOwners) {
		const ownerTargets = mockTargets.filter((t) => t.owner_id === owner.id);
		byOwner[owner.slug] = {
			total: ownerTargets.length,
			up: ownerTargets.filter((t) => t.state === 'up').length,
			down: ownerTargets.filter((t) => t.state === 'down').length,
			degraded: ownerTargets.filter((t) => t.state === 'degraded').length,
			unknown: ownerTargets.filter((t) => t.state === 'unknown').length
		};
	}
	return {
		state_counts: counts,
		open_incidents: mockIncidents.filter((i) => !i.closed_at).length,
		by_owner: byOwner
	};
}

// ---- Tree ------------------------------------------------------------------

function mockStats(t: Target): TargetStats {
	const base = t.type === 'http' ? 120 : t.type === 'ping' ? 6 : 15;
	const latency_24h = Array.from({ length: 24 }, (_, i) => {
		if (t.state === 'paused') return null;
		if (t.state === 'down' && i >= 22) return null;
		const wave = Math.sin((i + t.id) / 3) * 0.25 + ((i * 13 + t.id * 7) % 10) / 40;
		return Math.round(base * (1 + wave) * 10) / 10;
	});
	const u24 =
		t.state === 'down' ? 91.7 : t.state === 'degraded' ? 99.3 : t.state === 'paused' ? null : 100;
	const u30 =
		t.state === 'down'
			? 99.71
			: t.state === 'degraded'
				? 99.86
				: t.state === 'paused'
					? null
					: 99.98;
	return { uptime_24h: u24, uptime_30d: u30, latency_24h };
}

export function mockTree(): { data: TreeOwnerGroup[] } {
	const tree: TreeOwnerGroup[] = mockOwners.map((owner) => {
		const topLevel = mockTargets.filter((t) => t.owner_id === owner.id && !t.parent_id);
		return {
			owner,
			targets: topLevel.map((t) => ({
				target: t,
				stats: mockStats(t),
				children: mockTargets
					.filter((c) => c.parent_id === t.id)
					.map((c) => ({ target: c, stats: mockStats(c) }))
			}))
		};
	});
	return { data: tree };
}

// ---- Metrics (simulated time series) ---------------------------------------

function genSeries(name: string, base: number, jitter: number, points = 48): MetricRow[] {
	const rows: MetricRow[] = [];
	const stepMs = (3600 * 24 * 1000) / points; // 24h spread
	for (let i = 0; i < points; i++) {
		const ts = new Date(now.getTime() - (points - i) * stepMs).toISOString();
		const value = Math.max(0, base + (Math.random() - 0.5) * jitter * 2);
		rows.push({ ts, name, value: Math.round(value * 100) / 100 });
	}
	return rows;
}

export function mockMetrics(targetId: number): { data: MetricRow[] } {
	const t = mockTargets.find((t) => t.id === targetId);
	if (!t) return { data: [] };

	if (t.type === 'http') {
		return {
			data: [...genSeries('latency_ms', 80, 60), ...genSeries('ttfb_ms', 65, 50)]
		};
	}
	if (t.type === 'ping') {
		return {
			data: [
				...genSeries('rtt_avg_ms', 5, 3),
				...genSeries('jitter_ms', 0.3, 0.2),
				...genSeries('loss_pct', 0, 0.5)
			]
		};
	}
	if (t.type === 'tcp') {
		return {
			data: [...genSeries('latency_ms', 4, 2), ...genSeries('connect_ms', 3, 1.5)]
		};
	}
	return { data: [] };
}

// ---- Uptime ----------------------------------------------------------------

export function mockUptime(targetId: number): { data: UptimeWindow[] } {
	const t = mockTargets.find((t) => t.id === targetId);
	if (!t) return { data: [] };

	const isDown = t.state === 'down';
	const isDegraded = t.state === 'degraded';

	const pct24h = isDown ? 95 : isDegraded ? 99.1 : 100;
	const pct7d = isDown ? 97 : isDegraded ? 99.5 : 99.98;
	const pct30d = isDown ? 98.5 : isDegraded ? 99.7 : 99.99;
	const pct90d = isDown ? 99 : isDegraded ? 99.8 : 99.99;

	return {
		data: [
			{ window: '24h', uptime_pct: pct24h, total: 1440, up: Math.round((1440 * pct24h) / 100) },
			{
				window: '7d',
				uptime_pct: pct7d,
				total: 10080,
				up: Math.round((10080 * pct7d) / 100)
			},
			{
				window: '30d',
				uptime_pct: pct30d,
				total: 43200,
				up: Math.round((43200 * pct30d) / 100)
			},
			{
				window: '90d',
				uptime_pct: pct90d,
				total: 129600,
				up: Math.round((129600 * pct90d) / 100)
			}
		]
	};
}

// ---- Daily uptime (90-day strip) -----------------------------------------

export function mockDaily(targetId: number): DailyUptime[] {
	const t = mockTargets.find((t) => t.id === targetId);
	const out: DailyUptime[] = [];
	const days = 90;
	// Deterministic: a target "starts being monitored" 60 days ago for every 4th id.
	const firstDay = targetId % 4 === 0 ? 30 : 0;
	for (let i = 0; i < days; i++) {
		const day = new Date(now.getTime() - (days - 1 - i) * 86400 * 1000).toISOString().slice(0, 10);
		if (i < firstDay) {
			out.push({ day, uptime_pct: null, total: 0, up: 0 });
			continue;
		}
		const total = 1440;
		let pct = 100;
		if ((i * 7 + targetId) % 41 === 0) pct = 99.4;
		if (t?.state === 'down' && i === days - 1) pct = 92.5;
		if (t?.state === 'degraded' && i >= days - 3) pct = 99.2;
		out.push({ day, uptime_pct: pct, total, up: Math.round((total * pct) / 100) });
	}
	return out;
}
