<template>
  <div class="flex items-center gap-2" data-test="auth-logo">
    <img :src="logo" alt="" class="h-8 w-8 object-contain" />
    <span class="text-2xl font-bold leading-8 tracking-tight text-ink-900">AIStack</span>
  </div>
</template>

<script setup lang="ts">
const logo = `${import.meta.env.BASE_URL}logo-aistack.png`
</script>
