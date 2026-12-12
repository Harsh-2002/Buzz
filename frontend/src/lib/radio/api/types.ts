/**
 * Wire types for the Radio HTTP/SSE contract.
 *
 * Endpoint shapes follow the repository's docs/API.md.
 * The backend owns the final JSON; keep this module the single place the UI
 * adapts when a field is firmed up.
 */

export type ReactionKind = 'fire' | 'heart' | 'dance' | 'wow';

export const REACTION_KINDS: readonly ReactionKind[] = ['fire', 'heart', 'dance', 'wow'];

/** An opaque station-scoped track identifier. Never a Jellyfin path or URL. */
export interface Track {
	id: string;
	title: string;
	artist: string;
	artists?: string[];
	album?: string | null;
	durationMs: number;
	genres?: string[];
	/** Same-origin artwork route, when the state payload supplies one. */
	artUrl?: string | null;
	/** Optional presentation hint for generated fallback artwork. */
	palette?: [string, string, string];
}

export type SlotState = 'playing' | 'planned' | 'ended' | 'aborted';

export interface ProgramSlot {
	id: string;
	trackId: string;
	track: Track;
	state: SlotState;
	startSample: number;
	endSample: number;
	startAtMs: number;
	endAtMs: number;
	entryId?: string | null;
	decision?: string | null;
}

export interface QueueEntry {
	id: string;
	trackId: string;
	track: Track;
	rank: number;
	score: number;
	reason?: string | null;
	voteCount: number;
	votedByMe: boolean;
	/** This entry has been selected and can no longer receive votes. */
	locked: boolean;
	/** Server aggregate revision for this entry, when supplied. */
	revision?: number;
}

export interface Round {
	id: string;
	cutoffAtMs: number;
	cutoffSample: number;
	entries: QueueEntry[];
	algorithmVersion?: number;
}

export interface SessionIdentity {
	id: string;
	displayName: string;
	voteCap: number;
	/** Entry IDs the caller currently backs. */
	votes: string[];
	/** Track IDs the caller likes. */
	likes: string[];
	/** Reaction kinds already sent on the current slot. */
	reactions: ReactionKind[];
}

export interface ClockState {
	status: 'ok' | 'degraded';
	/** Station sample position at `serverTimeMs`, when supplied. */
	liveSample: number;
	/** Shared target playhead delay behind live, in milliseconds. */
	targetDelayMs?: number;
}

export type StationStatus = 'on_air' | 'warming' | 'bed' | 'degraded';

export interface StationInfo {
	status: StationStatus;
	showLabel: string;
	listeners: number;
	codec: 'aac' | 'mp3';
	bitrateKbps: number;
}

export interface RadioState {
	epoch: string;
	serverTimeMs: number;
	clock: ClockState;
	current: ProgramSlot | null;
	next?: ProgramSlot | null;
	recent: ProgramSlot[];
	round: Round | null;
	me: SessionIdentity;
	reactions: Record<ReactionKind, number>;
	station: StationInfo;
	csrfToken: string;
	/** Cursor for GET /events: `<epoch>:<seq>`. */
	eventCursor: string;
}

export type Transport = 'aac-native' | 'aac-mse' | 'mp3';

export interface PlaybackRequest {
	/** Supported transports in preference order. */
	transports: Transport[];
	prefer?: 'aac' | 'mp3';
	presence?: boolean;
}

export interface PlaybackSession {
	transport: Transport;
	url: string;
	epoch: string;
	serverTimeMs: number;
	liveSample: number;
	targetDelayMs: number;
	/** First audible AAC sample and encoder priming, when supplied. */
	startSample?: number;
	primingSamples?: number;
	/** Owner-only handle used by feedback and MP3 status. */
	handle?: string;
}

export interface PlaybackHandleStatus {
	handle: string;
	transport: Transport;
	targetSample?: number;
	firstFrameSample?: number;
	audibleStartSample?: number;
	primingSamples?: number;
	firstSample: number | null;
	startedAtMs: number | null;
	expiresAtMs: number | null;
}

export interface VoteResult {
	entryId: string;
	active: boolean;
	voteCount: number;
	revision: number;
	votesUsed: number;
}

export interface LikeResult {
	trackId: string;
	liked: boolean;
}

export interface ReactionResult {
	slotId: string;
	counts: Record<ReactionKind, number>;
	mine: ReactionKind[];
}

export interface FeedbackRequest {
	handle: string;
	sequence: number;
	positionMs: number;
	completed?: boolean;
	skip?: boolean;
}

export interface TrackAnalysis {
	trackId: string;
	durationMs: number;
	/** Base64-encoded 20 ms peak buckets, when supplied. */
	peaks: string;
	bpm: number | null;
	beats: number[] | null;
}

export interface TimeResponse {
	serverTimeMs: number;
	epoch: string;
	liveSample: number;
}

export interface InviteRedeemRequest {
	code: string;
	displayName?: string;
	deviceLabel?: string;
}

export interface InviteRedeemResponse {
	userId: string;
	displayName: string;
}

/* ---- SSE ---------------------------------------------------------------- */

export type RadioEventName =
	| 'program.changed'
	| 'queue.changed'
	| 'vote.changed'
	| 'reaction.batch'
	| 'station.status'
	| 'reset';

export interface RadioEventMeta {
	epoch: string;
	seq: number;
	serverTimeMs: number;
}

export interface RadioEvent<T> extends RadioEventMeta {
	data: T;
}

export interface ProgramChangedData {
	current: ProgramSlot | null;
	next?: ProgramSlot | null;
	recent?: ProgramSlot[];
}

export interface QueueChangedData {
	round: Round | null;
}

export interface VoteChangedData {
	entryId: string;
	voteCount: number;
	revision: number;
}

export interface ReactionBatchData {
	slotId: string;
	counts: Record<ReactionKind, number>;
	latestCueSample?: number;
}

export interface StationStatusData {
	status: StationStatus;
	listeners: number;
	showLabel?: string;
}

export interface ResetData {
	reason: 'out_of_range' | 'epoch_mismatch';
}

export interface RadioEventMap {
	'program.changed': ProgramChangedData;
	'queue.changed': QueueChangedData;
	'vote.changed': VoteChangedData;
	'reaction.batch': ReactionBatchData;
	'station.status': StationStatusData;
	reset: ResetData;
}

export interface ApiErrorBody {
	error: {
		code: string;
		message: string;
		retryAfterMs?: number;
	};
}
