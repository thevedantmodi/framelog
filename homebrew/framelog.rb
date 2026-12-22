# Template for Casks/framelog.rb in the thevedantmodi/homebrew-framelog tap.
# The release workflow rewrites only the version and sha256 lines in the tap,
# so any other change here must also be made in the tap by hand.
cask "framelog" do
  version "0.18.1"
  sha256 "ae9fd883732a76bac1683bb8330562c5f4deecb424a503d273a7df0acf9b8b8c"

  url "https://github.com/thevedantmodi/framelog/releases/download/v#{version}/Framelog-#{version}.dmg"
  name "Framelog"
  desc "Automated photo pipeline with SD card import, verified backups and safe-to-format checks"
  homepage "https://github.com/thevedantmodi/framelog"

  depends_on formula: "exiftool"
  depends_on formula: "git"
  depends_on formula: "rclone"

  app "Framelog.app"

  caveats <<~EOS
    Open Framelog from Applications, then click its menu bar icon and
    "Install core" to start the background daemon.
  EOS

  zap trash: [
    "~/Library/Application Support/Framelog",
    "~/Library/Logs/Framelog",
    "~/Library/LaunchAgents/com.framelog.core.plist",
  ]
end
