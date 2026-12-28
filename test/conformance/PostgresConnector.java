import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.DriverManager;
import java.sql.PreparedStatement;
import java.sql.ResultSet;

class PostgresConnector {
    public static void main(String[] args) throws Exception {
        String url = "jdbc:mysql://" + args[0]
                + "/demo?useSSL=false&useServerPrepStmts=true&emulateUnsupportedPstmts=false&socketTimeout=8000";
        try (Connection connection = DriverManager.getConnection(url, "demo", "demo_local_only")) {
            connection.setAutoCommit(false);
            try (PreparedStatement read = connection.prepareStatement(
                    "SELECT phone,note,email,active FROM jm_people WHERE id=?");
                 PreparedStatement write = connection.prepareStatement(
                         "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)")) {
                read.setLong(1, 1);
                try (ResultSet result = read.executeQuery()) {
                    if (!result.next()) {
                        throw new AssertionError("missing encrypted row");
                    }
                    if (!"13900139000".equals(result.getString("phone"))
                            || !"张三".equals(result.getString("note"))
                            || !"*****@example.org".equals(result.getString("email"))
                            || !result.getBoolean("active")) {
                        throw new AssertionError("unexpected encrypted row");
                    }
                }

                write.setLong(1, 7);
                write.setString(2, "13100131000");
                write.setString(3, "周九");
                write.setString(4, "java@example.org");
                if (write.executeUpdate() != 1) {
                    throw new AssertionError("insert affected rows");
                }
                read.setLong(1, 7);
                try (ResultSet result = read.executeQuery()) {
                    if (!result.next() || !"13100131000".equals(result.getString("phone"))) {
                        throw new AssertionError("transactional prepared read");
                    }
                }
            } finally {
                connection.rollback();
                connection.setAutoCommit(true);
            }

            DatabaseMetaData metadata = connection.getMetaData();
            try (ResultSet columns = metadata.getColumns(null, "demo", "jm_people", "phone")) {
                boolean found = false;
                while (columns.next()) {
                    if ("phone".equals(columns.getString("COLUMN_NAME"))) {
                        found = true;
                    }
                    if ("phone_cipher".equals(columns.getString("COLUMN_NAME"))) {
                        throw new AssertionError("JDBC metadata exposed physical phone_cipher");
                    }
                }
                if (!found) {
                    throw new AssertionError("JDBC metadata did not return logical phone column");
                }
            }
            System.out.println("JDBC PostgreSQL proxy OK " + metadata.getDriverVersion());
        }
    }
}
