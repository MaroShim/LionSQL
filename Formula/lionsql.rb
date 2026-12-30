class Lionsql < Formula
  desc "Autonomous high-concurrency embedded OLTP database engine (PGWire & TDS)"
  homepage "https://github.com/MaroShim/LionSQL"
  version "0.99.2"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.2/lionsql-darwin-arm64"
      sha256 "29d3e3c911ffc0a7a35f2349fe4eec50b7154dd225683d7b4d78c67bc7ff4456"

      def install
        bin.install "lionsql-darwin-arm64" => "lionsql"
      end
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.2/lionsql-linux-amd64"
      sha256 "d10d2f2c3be9d0793f1b42a36f8bbcb9eae8a3457a90e5af972cb72f0841a8af"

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
