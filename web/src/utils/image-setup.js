const styles = {
  unattended: 'success',
  auto_install: 'primary',
  auto_init: 'primary',
  environment: 'warning',
  network: 'warning',
  boot: 'warning',
  installer: 'warning',
  check_desktop: 'warning',
  host_required: 'warning',
  limited: 'danger',
  unverified: 'info'
}

export function imageSetup(image, locale) {
  const mode = Object.prototype.hasOwnProperty.call(styles, image?.setupMode) ? image.setupMode : 'unverified'
  const zh = locale?.startsWith('zh')
  const localized = zh ? image?.descriptionZh : image?.descriptionEn
  const legacy = image?.description?.trim() || ''
  const matching = /\p{Script=Han}/u.test(legacy) === zh
  return {
    mode,
    type: styles[mode],
    description: localized?.trim() || (matching ? legacy : '')
  }
}
