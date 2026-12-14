<template>
  <div class="flex items-center" data-test="auth-logo">
    <img :src="expandedLogo" alt="AIStack" class="h-8 w-auto object-contain" />
  </div>
</template>

<script setup lang="ts">
const expandedLogo = `${import.meta.env.BASE_URL}aistack-expanded.png`
</script>
