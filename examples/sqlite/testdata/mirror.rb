require "active_support"
require "active_support/rails"
require "active_support/core_ext"
require "active_storage/service"
require "active_storage/service/disk_service"
require "active_storage/service/mirror_service"
require "tmpdir"
require "tempfile"
require "openssl"
require "stringio"
require "timeout"

# No database metadata for this original.
class ActiveStorage::Blob
  def self.find_by(key:) = nil
end

Timeout.timeout(10) do
  Dir.mktmpdir do |root|
    disk = ActiveStorage::Service::DiskService
    primary = disk.new(root: File.join(root, "shop"))
    copy = disk.new(root: File.join(root, "backup"))
    service = ActiveStorage::Service::MirrorService.new(primary: primary, mirrors: [copy])
    key = "original"
    data = STDIN.binmode.read
    checksum = primary.compute_checksum(StringIO.new(data))
    primary.upload(key, StringIO.new(data), checksum: checksum)
    service.mirror(key, checksum: checksum)
    abort "mirror content" unless copy.download(key) == data
    copy.upload(key, StringIO.new("already present"))
    service.mirror(key, checksum: checksum)
    abort "overwrite" unless copy.download(key) == "already present" && service.download(key) == data
    copy.delete(key)

    # Pause after the primary has been read but before publishing the copy.
    started, resume = Queue.new, Queue.new
    copy.define_singleton_method(:upload) do |*args, **options|
      started << true
      resume.pop
      super(*args, **options)
    end
    remover = ActiveStorage::Service::MirrorService.new(primary: primary, mirrors: [copy])
    worker = Thread.new { service.mirror(key, checksum: checksum) }
    started.pop
    remover.delete(key)
    resume << true
    worker.value
    abort "unexpected delete order" if primary.exist?(key) || !copy.exist?(key)
    remover.delete(key)
    abort "retry left a copy" if copy.exist?(key)
  end
end
