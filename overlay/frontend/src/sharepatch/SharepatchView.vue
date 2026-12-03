<template>
  <AppLayout>
    <div class="space-y-6">
      <SharepatchPanel />
      <SharepatchAccounts />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import SharepatchPanel from './SharepatchPanel.vue'
import SharepatchAccounts from './SharepatchAccounts.vue'
</script>
