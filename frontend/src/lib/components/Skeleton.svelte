<script lang="ts">
	interface Props {
		width?: string;
		height?: string;
		radius?: string;
		class?: string;
	}

	let {
		width = '100%',
		height = '0.75rem',
		radius,
		class: className = ''
	}: Props = $props();
</script>

<span
	class="skeleton {className}"
	style:width
	style:height
	style:border-radius={radius}
	aria-hidden="true"
></span>
