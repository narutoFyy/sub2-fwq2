<template>
  <div class="ten-meter" data-testid="ten-progress">
    <div class="ten-meter__head">
      <strong>{{ left ? t('gacha.progress.left', { n: left }, left) : t('gacha.progress.ready') }}</strong>
      <span>{{ t('gacha.stage.tickets', tickets) }}</span>
    </div>
    <div class="ten-meter__track" role="progressbar" :aria-label="t('gacha.stage.ten')" :aria-valuenow="10 - left" aria-valuemin="0" aria-valuemax="10">
      <i v-for="n in 10" :key="n" :class="{ filled: n <= tickets }" />
    </div>
    <div v-if="terms" class="ten-meter__invite">
      <p>
        <span v-for="line in terms.lines" :key="line" class="term">{{ line }}</span>
        <span v-if="terms.limit" class="limit">{{ terms.limit }}</span>
      </p>
      <button v-if="terms.canInvite" type="button" :disabled="copying" @click="copyLink">
        <Icon name="copy" size="sm" />{{ t('gacha.invite.copy') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useInviteCopy } from './useInviteCopy'
import type { InviteTerms } from './useInviteTerms'

const props = defineProps<{ tickets: number; terms: InviteTerms }>()
const left = computed(() => Math.max(0, 10 - props.tickets))
const { t } = useI18n()
const { copying, copyLink } = useInviteCopy(() => !!props.terms?.canInvite)
</script>

<style scoped>
.ten-meter {
  width: min(100%, 620px);
  border: 1px solid #d5b57438;
  border-radius: 16px;
  background: linear-gradient(115deg, #bc873318, #e7d09c08);
  padding: 14px 18px;
  color: #ded4c1;
  text-align: left;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
.ten-meter__head, .ten-meter__invite {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 14px;
}
strong { color: #f8dda3; font-size: 16px; }
.ten-meter__track { display: flex; gap: 4px; margin-top: 9px; }
i { flex: 1; height: 6px; border-radius: 3px; background: #ffffff1f; }
.filled { background: linear-gradient(90deg, #ce9950, #f7d89c); box-shadow: 0 0 10px #e1ab4c38; }
.ten-meter__invite { margin-top: 12px; }
p { flex: 1 1 245px; line-height: 1.6; text-wrap: balance; }
.term + .term::before { content: ' · '; }
.limit { display: block; color: #c1b9aa; }
button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  border-radius: 24px;
  background: #f5ddac;
  color: #301f08;
  padding: 10px 15px;
  font-weight: 600;
}
button:hover { background: #ffebc7; }
button:disabled { opacity: 0.6; }
@media (max-width: 580px) {
  .ten-meter { padding: 12px 14px; }
  .term { display: block; }
  .term + .term::before { content: none; }
  button { flex: 1 0 100%; }
}
</style>
