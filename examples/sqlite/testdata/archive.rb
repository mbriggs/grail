require "active_support"
require "active_support/rails"
require "active_support/core_ext"
require "active_storage/service"
require "active_storage/errors"
require "active_storage/service/s3_service"
require "openssl"

service = ActiveStorage::Service::S3Service.new(
  bucket: "shop", endpoint: ARGV.fetch(0), force_path_style: true,
  access_key_id: "test", secret_access_key: "test", region: "us-east-1",
  retry_limit: 0, request_checksum_calculation: "when_required",
  upload: { multipart_threshold: 5.megabytes }
)

ARGV.drop(1).each do |key|
  failed = false
  begin
    File.open(key, "rb") { |io| service.upload(key, io) }
  rescue Aws::S3::MultipartUploadError
    failed = true
  end
  abort "unexpected upload result for #{key}" unless failed == key.start_with?("fail")
end
