<script lang="ts">
	import StatePanel from './StatePanel.svelte';

	interface Props {
		message?: string;
		onRetry: () => void;
	}

	let { message = "Can't reach your server.", onRetry }: Props = $props();
</script>

<StatePanel
	title="Something went wrong"
	message={message}
	actionLabel="Retry"
	onAction={onRetry}
	tone="error"
/>
