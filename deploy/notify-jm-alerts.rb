#!/usr/bin/ruby

require "digest"
require "fileutils"
require "json"
require "open3"
require "time"

host = ENV.fetch("JM_MONITOR_HOST", "192.168.0.34")
key = ENV.fetch("JM_MONITOR_KEY", File.expand_path("~/.ssh/jm_monitor_ed25519"))
state_dir = File.expand_path("~/Library/Application Support/jm-alerts")
state_file = File.join(state_dir, "state.json")
log_file = File.expand_path("~/Library/Logs/jm-alert-notifications.log")

FileUtils.mkdir_p(state_dir)

def notify(title, message, log_file)
  script = "on run argv\n" \
           "display notification (item 2 of argv) with title (item 1 of argv)\n" \
           "end run"
  system("/usr/bin/osascript", "-e", script, title, message)
  File.open(log_file, "a") do |file|
    file.puts("#{Time.now.iso8601} | #{title} | #{message}")
  end
end

previous = {}
begin
  previous = JSON.parse(File.read(state_file))
rescue StandardError
  previous = {}
end

stdout, _stderr, status = Open3.capture3(
  "/usr/bin/ssh",
  "-i", key,
  "-o", "BatchMode=yes",
  "-o", "ConnectTimeout=5",
  "-o", "StrictHostKeyChecking=yes",
  "jmmonitor@#{host}",
  "jm-monitor alerts"
)

current = {}
if !status.success?
  unless previous.key?("__connection__")
    notify("jm 监控不可达", "无法读取 192.168.0.34 的 Alertmanager 告警", log_file)
  end
  current["__connection__"] = { "alertname" => "MonitorConnection", "severity" => "critical" }
else
  if previous.key?("__connection__")
    notify("jm 监控恢复", "Alertmanager 连接已恢复", log_file)
  end
  begin
    alerts = JSON.parse(stdout)
  rescue JSON::ParserError => error
    unless previous.key?("__parse__")
      notify("jm 告警解析失败", error.message[0, 180], log_file)
    end
    alerts = []
    current["__parse__"] = { "alertname" => "MonitorParse", "severity" => "warning" }
  end
  alerts.each do |alert|
    labels = alert["labels"] || {}
    fingerprint = alert["fingerprint"]
    fingerprint = Digest::SHA256.hexdigest(labels.sort.to_json) if fingerprint.nil? || fingerprint.empty?
    current[fingerprint] = labels
    next if previous.key?(fingerprint)
    severity = labels["severity"] || "warning"
    title = "[#{severity}] #{labels['alertname'] || 'jm alert'}"
    summary = (alert["annotations"] || {})["summary"] || "jm 产生新告警"
    notify(title, summary, log_file)
  end
end

(previous.keys - current.keys).each do |fingerprint|
  next if %w[__connection__ __parse__].include?(fingerprint)
  labels = previous[fingerprint] || {}
  notify("jm 告警恢复", "#{labels['alertname'] || fingerprint} 已恢复", log_file)
end

temporary = "#{state_file}.tmp-#{Process.pid}"
File.write(temporary, JSON.pretty_generate(current))
File.rename(temporary, state_file)
