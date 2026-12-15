// No keys, codes, IDs or other business data travel with invalidations.
export type CustomerList = 'keys' | 'redeem'
function eventName(list: CustomerList) {
  return 'customer-list:invalidate:' + list
}
export function invalidateList(list: CustomerList) {
  window.dispatchEvent(new Event(eventName(list)))
}
export function onListInvalidated(list: CustomerList, reload: () => Promise<void>) {
  const receive = () => void reload()
  window.addEventListener(eventName(list), receive)
  return () => window.removeEventListener(eventName(list), receive)
}
