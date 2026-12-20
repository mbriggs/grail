# Still images, audio duration and video playback

Run `media.Prepare` in a background worker with FFmpeg and ffprobe on
its PATH. Use a build with libx264, AAC and PNG support. Keep the
original available for download, including when conversion fails.

Use the type from `storage.Upload.MediaType()`. When
`media.StillImage(mediaType)` is true, Prepare renders the first frame
as a PNG in `result.Poster`, fitting within 1200 × 800. It selects
TIFF, AV1 for AVIF, or HEVC for HEIC. The worker needs FFmpeg support
for the container and decoder. Some builds cannot read HEIC files.
For tiled AVIF and HEIC photos, use matching versions of ffprobe and
FFmpeg with tile grid support. The worker checks the combined tile area
and padded canvas before asking FFmpeg to assemble the visible image.
Still images have a ten-second conversion deadline, a 16-million-pixel
decode limit and a 4 MiB output limit. Use `storage.Thumbnail` for
JPEG, GIF, PNG and WebP.

```go
result, err := media.Prepare(ctx, original, mediaType)
if err != nil {
    return err
}
if result.Duration > 0 {
    return saveAudioSeconds(ctx, messageID, result.Duration)
}
if result.MP4 != nil {
    defer result.MP4.Close()
}
if result.Warning != nil {
    logger.Warn("partial video conversion", "error", result.Warning)
}
return publish(ctx, messageID, result.Poster, result.MP4)
```

Pass a reader positioned at the start and the detected media type.
For a supported audio type, Prepare returns the duration in seconds from
the first audio stream or, for formats such as WebM, the container.
An absent audio stream or unknown duration returns `media.ErrMedia`.
Audio probing requires only ffprobe.

For video, Prepare attempts a PNG poster up to 1200 × 800. It uses
the next keyframe, scene change or frame at five seconds,
falling back to the first frame on short clips. Cover art is ignored.
For 8-bit 4:2:0 H.264 (`yuv420p`) with optional AAC, Prepare writes a
new MP4 without re-encoding, even for MP4 inputs. This strips source
metadata from the playback copy. Other videos get an
H.264 copy up to 1920 × 1920 with AAC when audio is present. Copies
use the first video and first audio track. Use `storage.Preview` and
`storage.ServeMP4` for authorized requests for these generated files.

The worker stages up to 256 MiB of input on temporary disk and rejects
copies at or above 256 MiB. Tools share a 15-minute deadline.
Video frames are limited to 16 million pixels. If the ten-second poster
deadline expires, Prepare still attempts any required playback copy.
When one output succeeds and the other fails with `media.ErrMedia`,
Prepare returns the completed output, sets `result.Warning` and returns
a nil error. Check each field before publishing its URL. A failed output
is nil. If neither output succeeds, handle the returned error.

Give the source reader its own cancellation path. Restrict worker memory, disk,
CPU, network and filesystem access separately. Process flags limit
formats, protocols and pixels but do not sandbox the codecs. A hard kill
can leave temporary files. Use a private temporary directory with cleanup
on worker restart.

[Campfire](../../examples/campfire/chat/media.go) treats `media.ErrMedia`
as a failed conversion, reports it and keeps the original. This includes
a nonzero codec exit. Check installed encoders if many files fail.
Missing executables and storage errors propagate to job retries.
