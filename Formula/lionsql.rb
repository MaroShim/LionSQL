class Lionsql < Formula
  desc "Autonomous high-concurrency embedded OLTP database engine (PGWire & TDS)"
  homepage "https://github.com/MaroShim/LionSQL"
  version "0.99.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.0/lionsql-darwin-arm64"
      sha256 "e1eea3dcab286f6c1f5178910856b37dd68096471b1e044ae20cd6775113f9b0"

      def install
        bin.install "lionsql-darwin-arm64" => "lionsql"
      end
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/MaroShim/LionSQL/releases/download/v0.99.0/lionsql-linux-amd64"
      sha256 "a61095e37ba2a894cafeeb8d14b5100a38ca6fe106f8e31649f705286ff2736d"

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
