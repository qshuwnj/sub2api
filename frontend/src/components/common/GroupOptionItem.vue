<template>
  <div
    class="flex min-w-0 flex-1 items-start justify-between gap-3"
    :class="highlight && [
      'groupOptionItemHighlight',
      highlight === 'gold' && 'groupOptionItemGold',
      highlight === 'violet' && 'groupOptionItemViolet',
      selected && 'groupOptionItemSelected'
    ]"
  >
    <!-- Left: name + description -->
    <div
      class="flex min-w-0 flex-1 flex-col items-start"
      :title="description || undefined"
    >
      <!-- Row 1: platform badge (name bold) -->
      <GroupBadge
        :name="name"
        :platform="platform"
        :subscription-type="subscriptionType"
        :show-rate="false"
        :truncate="!highlight"
        class="groupOptionItemBadge"
      />
      <!-- Row 2: description with top spacing -->
      <span
        v-if="description"
        class="groupOptionItemDescription mt-1.5 w-full whitespace-pre-line [overflow-wrap:anywhere] text-left text-xs leading-relaxed text-gray-500 dark:text-gray-400 line-clamp-3"
      >
        {{ description }}
      </span>
    </div>

    <!-- Right: rate pill + checkmark (vertically centered to first row) -->
    <div class="flex shrink-0 items-center gap-2 pt-0.5">
      <div class="flex shrink-0 flex-col items-end gap-1">
        <!-- Rate pill (platform color) -->
        <span v-if="rateMultiplier !== undefined" :class="['inline-flex items-center whitespace-nowrap rounded-full px-3 py-1 text-xs font-semibold', highlight ? 'groupOptionItemRate' : ratePillClass]">
          <template v-if="hasCustomRate">
            <span class="mr-1 line-through opacity-50">{{ rateMultiplier }}x</span>
            <span class="font-bold">{{ userRateMultiplier }}x</span>
          </template>
          <template v-else>
            {{ rateMultiplier }}x {{ t('admin.groups.rateLabel') }}
          </template>
        </span>
        <span
          v-if="hasPeakRate"
          class="inline-flex items-center whitespace-nowrap rounded-full bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
          :title="peakRateTitle"
        >
          {{ peakRateText }}
        </span>
      </div>
      <!-- Checkmark -->
      <svg
        v-if="showCheckmark && selected"
        class="groupOptionItemCheck h-4 w-4 shrink-0 text-primary-600 dark:text-primary-400"
        fill="none"
        stroke="currentColor"
        viewBox="0 0 24 24"
        stroke-width="2"
      >
        <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
      </svg>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import GroupBadge from './GroupBadge.vue'
import type { SubscriptionType, GroupPlatform } from '@/types'
import { useAppStore } from '@/stores/app'
import { formatPeakRateWindow, serverTimezoneLabel } from '@/utils/peak-rate'

const { t } = useI18n()

interface Props {
  name: string
  platform: GroupPlatform
  subscriptionType?: SubscriptionType
  rateMultiplier?: number
  userRateMultiplier?: number | null
  peakRateEnabled?: boolean
  peakStart?: string
  peakEnd?: string
  peakRateMultiplier?: number
  description?: string | null
  selected?: boolean
  showCheckmark?: boolean
  highlight?: 'rose' | 'gold' | 'violet' | false
}

const props = withDefaults(defineProps<Props>(), {
  subscriptionType: 'standard',
  selected: false,
  showCheckmark: true,
  highlight: false,
  userRateMultiplier: null,
  peakRateEnabled: false
})

// Whether user has a custom rate different from default
const hasCustomRate = computed(() => {
  return (
    props.userRateMultiplier !== null &&
    props.userRateMultiplier !== undefined &&
    props.rateMultiplier !== undefined &&
    props.userRateMultiplier !== props.rateMultiplier
  )
})

const appStore = useAppStore()

const hasPeakRate = computed(() => {
  return Boolean(props.peakRateEnabled && props.peakStart && props.peakEnd)
})

const peakRateText = computed(() => {
  return formatPeakRateWindow(
    {
      peak_rate_enabled: props.peakRateEnabled,
      peak_start: props.peakStart,
      peak_end: props.peakEnd,
      peak_rate_multiplier: props.peakRateMultiplier
    },
    serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset)
  )
})

const peakRateTitle = computed(() => {
  return t('common.peakRateTooltip', { window: peakRateText.value })
})

// Rate pill color matches platform badge color
const ratePillClass = computed(() => {
  switch (props.platform) {
    case 'anthropic':
      return 'bg-amber-50 text-amber-700 dark:bg-amber-900/20 dark:text-amber-400'
    case 'openai':
      return 'bg-green-50 text-green-700 dark:bg-green-900/20 dark:text-green-400'
    case 'gemini':
      return 'bg-sky-50 text-sky-700 dark:bg-sky-900/20 dark:text-sky-400'
    default: // antigravity and others
      return 'bg-violet-50 text-violet-700 dark:bg-violet-900/20 dark:text-violet-400'
  }
})
</script>

<style scoped>
/* Bold the group name inside GroupBadge when used in dropdown option */
.groupOptionItemBadge :deep(span.truncate) {
  font-weight: 600;
}

.groupOptionItemHighlight {
  --option-accent: #97248d;
  --option-stripe: linear-gradient(#fb6284, #b459f0);
  --option-heading: #811736;
  --option-description: #594753;
  --option-border: #ecaaba;
  --option-badge: rgb(190 24 93 / 8%);
  --option-rate-background: linear-gradient(100deg, #b72445, #97248d);
  --option-rate-color: #fff;
  position: relative;
  width: 100%;
  padding: 9px 11px 9px 13px;
  overflow: hidden;
  border: 1px solid var(--option-border);
  border-radius: 8px;
  background: linear-gradient(110deg, #ffc2c7 0%, #ffdae1 47%, #f2dbfb 100%);
  transition: border-color 150ms, box-shadow 150ms;
}

.groupOptionItemHighlight::before {
  position: absolute;
  top: 6px;
  bottom: 6px;
  left: 0;
  width: 3px;
  border-radius: 0 3px 3px 0;
  background: var(--option-stripe);
  content: '';
}

.groupOptionItemHighlight:hover,
.groupOptionItemHighlight.groupOptionItemSelected {
  border-color: var(--option-accent);
  box-shadow: inset 0 0 0 1px var(--option-accent);
}

.groupOptionItemHighlight .groupOptionItemBadge {
  max-width: 100%;
  padding-inline: 4px;
  background: var(--option-badge);
  color: var(--option-heading);
  font-weight: 600;
}

.groupOptionItemHighlight .groupOptionItemDescription {
  color: var(--option-description);
}

.groupOptionItemHighlight .groupOptionItemCheck {
  color: var(--option-heading);
}

.groupOptionItemRate {
  background: var(--option-rate-background);
  color: var(--option-rate-color);
}

.groupOptionItemHighlight.groupOptionItemViolet {
  --option-heading: #6c277d;
  --option-border: #d8b9e9;
  --option-rate-background: linear-gradient(100deg, #a52a68, #693ba7);
  background: linear-gradient(110deg, #fbd0e4 0%, #f4d6f4 47%, #dec6ff 100%);
}

:global(.dark .groupOptionItemHighlight) {
  --option-heading: #fecdd3;
  --option-description: #f5d5e2;
  --option-border: #9d386a;
  --option-badge: rgb(251 113 133 / 10%);
  background: linear-gradient(110deg, #422334, #392038);
}

:global(.dark .groupOptionItemHighlight.groupOptionItemViolet) {
  --option-heading: #ead2fa;
  --option-border: #87629d;
  background: linear-gradient(110deg, #422334 0%, #392038 47%, #362448 100%);
}

.groupOptionItemHighlight.groupOptionItemGold,
:global(.dark .groupOptionItemHighlight.groupOptionItemGold) {
  --option-accent: #e4bd68;
  --option-stripe: linear-gradient(#f4d889, #a97727);
  --option-heading: #f2d27e;
  --option-description: #c3b99f;
  --option-border: #c99d45;
  --option-badge: rgb(214 170 70 / 12%);
  --option-rate-background: linear-gradient(100deg, #3b2c17, #2b2418);
  --option-rate-color: #f0cc72;
  background: linear-gradient(112deg, #171717 0%, #242018 44%, #342817 100%);
  box-shadow: inset 3px 0 0 #e4bd68, 0 0 0 1px rgb(226 185 85 / 13.3%);
}

.groupOptionItemGold .groupOptionItemRate {
  box-shadow: inset 0 0 0 1px rgb(152 115 51 / 53.3%);
}
</style>
