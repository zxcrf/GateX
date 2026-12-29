<template>
  <!--
    业务用量看板 (docs/gatex/design/business-token-board.md §6.2): the shell waits for the SERVER's zone (§3.1: every
    day, week and hour bucket is cut in it, never in the browser's), then the board builds its window and reads.
  -->
  <BusinessBoardBody v-if="ready" />
  <Page v-else>
    <div class="gx-card p-4" data-test="board-zone-wait">
      <GxSkeleton height="24px" width="40%" />
      <GxSkeleton class="mt-3" height="120px" />
    </div>
  </Page>
</template>

<script setup lang="ts">
import { GxSkeleton } from '@/components/base'
import { Page } from '@/components/house'
import { useServerZone } from '@/views/dashboard/useServerZone'
import BusinessBoardBody from './BusinessBoardBody.vue'

const { ready } = useServerZone()
</script>
