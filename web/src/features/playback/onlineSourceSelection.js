export function isPlayableOnlineSource(source) {
  return Boolean(source && (source.stream_url || source.iframe_url))
}

export function isTrailerOnlineSource(source) {
  return String(source?.kind || '').toLowerCase() === 'trailer'
}

// Select a playable source from several resolvers running in parallel. When a
// trailer is preferred, a playable non-trailer is held for `graceMs` so a
// slightly slower trailer can still win; otherwise the first result wins.
export function selectOnlineSource(tasks, { preferTrailer = false, graceMs = 2500 } = {}) {
  const list = (Array.isArray(tasks) ? tasks : []).filter((task) => task?.promise)
  if (!list.length) {
    return Promise.reject(new Error('no online source task'))
  }
  return new Promise((resolve, reject) => {
    let settled = 0
    let winner = null
    let trailer = null
    let lastError = null
    let graceTimer = null
    let done = false

    const cleanup = () => {
      if (graceTimer) {
        clearTimeout(graceTimer)
        graceTimer = null
      }
    }
    const finish = (entry) => {
      if (done) return
      done = true
      cleanup()
      resolve(entry)
    }
    const fail = (error) => {
      if (done) return
      done = true
      cleanup()
      reject(error)
    }
    const settle = () => {
      settled += 1
      if (settled < list.length) return
      if (trailer) finish(trailer)
      else if (winner) finish(winner)
      else fail(lastError || new Error('no online source'))
    }

    list.forEach((task) => {
      Promise.resolve(task.promise)
        .then((source) => {
          if (done) return
          if (isPlayableOnlineSource(source)) {
            const entry = { source, key: task.key }
            if (preferTrailer && isTrailerOnlineSource(source)) {
              trailer = entry
              finish(entry)
              return
            }
            if (!winner) {
              winner = entry
              if (!preferTrailer) {
                finish(entry)
                return
              }
              if (graceMs > 0) {
                graceTimer = setTimeout(() => {
                  graceTimer = null
                  if (!done && !trailer && winner) finish(winner)
                }, graceMs)
              }
            }
          }
          settle()
        })
        .catch((error) => {
          if (done) return
          lastError = error || lastError
          settle()
        })
    })
  })
}
