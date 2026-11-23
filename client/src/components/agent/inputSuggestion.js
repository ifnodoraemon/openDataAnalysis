import { ref } from "vue";

/**
 * Shared reactive ref for frame-card click → InputBar prefill.
 * AgentPanel sets it; InputBar watches and clears it.
 */
export const inputSuggestion = ref(null);
