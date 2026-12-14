class Lionsql < Formula
  desc "Autonomous high-concurrency embedded OLTP database engine (PGWire & TDS)"
  homepage "https://github.com/MaroShim/LionSQL"
  version "0.97.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.97.0/lionsql-darwin-arm64"
      sha256 "f17fc00d9ed902266a515615ac7c419e118a61d934f0fb0e954087527e59697f"

      def install
        bin.install "lionsql-darwin-arm64" => "lionsql"
      end
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.97.0/lionsql-linux-amd64"
      sha256 "90d8a103ad7bf5d287b57859ab721b052f3eaba4516fd2f36057c291987f2ba7"

      def install
        bin.install "lionsql-linux-amd64" => "lionsql"
      end
    end
  end

  def post_install
    (var/"lionsql").mkpath
  end

  service do
    run [opt_bin/"lionsql", "-data-dir", var/"lionsql", "-pg", ":5433", "-tds", ":1433", "-http", ":8090"]
    keep_alive true
    working_dir var/"lionsql"
    log_path var/"log/lionsql.log"
    error_log_path var/"log/lionsql.log"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/lionsql version")
  end
end
