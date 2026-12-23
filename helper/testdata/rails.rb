# Rewrites rails.json from cases.txt. Run it inside a Rails 8.1 application:
#   TZ=UTC bin/rails runner path/to/helper/testdata/rails.rb
require "json"
view = ActionView::Base.empty
results = File.readlines(File.join(__dir__, "cases.txt"), chomp: true).filter_map do |line|
  next if line.empty? || line.start_with?("#")
  name, rest = line.match(/\A(\w+)(.*)\z/m).captures
  rest = rest.sub(/, ""\)\z/, ")") if %w[MailTo PhoneTo SMSTo].include?(name)
  # Rails takes class name groups and options without a trailing hash.
  { call: line, html: ERB::Util.html_escape(view.instance_eval(name.underscore + rest)).to_s }
end
File.write(File.join(__dir__, "rails.json"), JSON.pretty_generate({ rails: Rails.version, cases: results }) + "\n")
