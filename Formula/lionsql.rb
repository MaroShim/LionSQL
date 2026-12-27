class Lionsql < Formula
  desc "Autonomous high-concurrency embedded OLTP database engine (PGWire & TDS)"
  homepage "https://github.com/MaroShim/LionSQL"
  version "0.99.1"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.1/lionsql-darwin-arm64"
      sha256 "59e0138c25876ec118c8aed41b641b1bbb91f78d073b4031c951400606e6dd1a"

      def install
        bin.install "lionsql-darwin-arm64" => "lionsql"
      end
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.1/lionsql-linux-amd64"
      sha256 "41b87366c919122d6cb67f8efb6d62355b5c989dc903a82cd7fd43d0b4c44a4d"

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
