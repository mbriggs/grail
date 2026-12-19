import {audioTime} from "./audio.js"

const formats = {"audio/mp4":"m4a", "audio/webm":"webm", "audio/ogg":"ogg"}

export function voiceNotes(form, add, signal) {
  const button = form.querySelector("#record")
  const display = form.querySelector("#recording")
  const limit = Number(form.querySelector("#files").dataset.limit) || Infinity
  const status = form.querySelector("[role=status]")
  if (!button || !navigator.mediaDevices?.getUserMedia || !window.MediaRecorder) return
  const mimeType = Object.keys(formats).find(type => MediaRecorder.isTypeSupported(type))
  if (!mimeType) return

  // The pending request owns the stream until recording and duration
  // repair finish. Leaving the room invalidates even a late permission grant.
  let current
  button.hidden = false
  button.onclick = async () => {
    if (current) return current.stop?.()
    const session = current = {}
    status.textContent = ""
    let stream
    try {
      stream = await navigator.mediaDevices.getUserMedia({audio:true})
      if (session !== current || form.inert) return
      const recorder = new MediaRecorder(stream, {mimeType})
      session.finished = record(recorder, session, display, button, limit).then(file => {
        if (session !== current) return false
        add([file])
        return true
      })
      await session.finished
    } catch {
      if (session === current) status.textContent = stream ? "Could not record a voice note." : "Campfire can't use your microphone."
    } finally {
      stream?.getTracks().forEach(track => track.stop())
      if (session === current) current = null
    }
  }

  // A disconnected room disables the whole form, including Stop.
  const offline = new MutationObserver(() => {
    if (form.inert) finish()
  })
  offline.observe(form, {attributes:true, attributeFilter:["inert"]})
  signal.addEventListener("abort", () => {
    offline.disconnect()
    current?.stop?.()
    current = null
  })
  return finish

  function finish() {
    // The browser can grant permission after sending or reconnecting.
    // Forget the pending request so its stream is released on arrival.
    if (!current?.finished) {
      current = null
      return
    }
    current.stop?.()
    return current.finished
  }
}

async function record(recorder, session, display, button, limit) {
  const chunks = []
  let size = 0
  const stopped = new Promise((resolve, reject) => {
    recorder.ondataavailable = ({data}) => {
      size += data.size
      chunks.push(data)
      if (size > limit) session.stop()
    }
    recorder.onstop = resolve
    recorder.onerror = reject
  })
  const tracks = recorder.stream.getTracks()
  session.stop = () => {
    if (recorder.state === "recording") recorder.stop()
    for (const track of tracks) track.stop()
  }
  recorder.start(1000)
  const start = performance.now()
  display.hidden = false
  button.ariaLabel = "Stop recording"
  button.classList.add("recording")
  const time = display.querySelector("time")
  time.textContent = "0:00"
  const timer = setInterval(() => time.textContent = audioTime((performance.now()-start)/1000), 250)
  let close
  try {
    close = visualize(display.querySelector("canvas"), recorder.stream)
    await stopped
  } finally {
    session.stop()
    clearInterval(timer)
    close?.()
    display.hidden = true
    button.ariaLabel = "Record a voice note"
    button.classList.remove("recording")
  }
  if (!size) throw new Error("Empty recording")
  const type = recorder.mimeType.split(";")[0]
  let blob = new Blob(chunks, {type})
  if (type === "audio/webm" && size <= limit) {
    const elapsed = performance.now()-start
    const {default:fixDuration} = await import("./fix-webm-duration.js")
    blob = await fixDuration(blob, elapsed, {logger:false})
  }
  return new File([blob], "Voice note." + formats[type], {type})
}

function visualize(canvas, stream) {
  if (!window.AudioContext) return
  const context = new AudioContext()
  const analyzer = context.createAnalyser()
  context.createMediaStreamSource(stream).connect(analyzer)
  const samples = new Uint8Array(analyzer.frequencyBinCount)
  const ctx = canvas.getContext("2d")
  ctx.clearRect(0, 0, canvas.width, canvas.height)
  const timer = setInterval(() => {
    analyzer.getByteTimeDomainData(samples)
    let peak = 0
    for (const sample of samples) peak = Math.max(peak, Math.abs(sample - 128))
    const height = Math.max(2, Math.min(canvas.height, peak))
    ctx.drawImage(canvas, -5, 0)
    ctx.clearRect(canvas.width-5, 0, 5, canvas.height)
    ctx.fillRect(canvas.width-5, (canvas.height-height)/2, 3, height)
  }, 100)
  return () => {
    clearInterval(timer)
    context.close()
  }
}
