const JAV_PROVIDER_USER = 3

function normalizeCoverCropPosition(value) {
  if (value == null || value === '') return 1
  const position = Number(value)
  return Number.isFinite(position) ? Math.min(1, Math.max(0, position)) : 1
}

export function getTagClass(tag, highSaturation) {
  const isUser = Number(tag?.provider) === JAV_PROVIDER_USER
  if (isUser) {
    return highSaturation
      ? 'bg-emerald-500 text-white hover:bg-emerald-600'
      : 'bg-emerald-200 text-emerald-700 hover:bg-emerald-300 dark:bg-emerald-500 dark:text-white dark:hover:bg-emerald-600'
  }
  return highSaturation
    ? 'bg-orange-500 text-white hover:bg-orange-600'
    : 'bg-orange-200 text-orange-700 hover:bg-orange-300 dark:bg-orange-500 dark:text-white dark:hover:bg-orange-600'
}

export function getCoverImageStyle(portrait, cropPosition) {
  return portrait
    ? {
        className: 'object-cover object-right',
        style: { objectPosition: `${normalizeCoverCropPosition(cropPosition) * 100}% center` },
      }
    : { className: 'object-contain object-top', style: undefined }
}
