import java.sql.*;
import java.io.ByteArrayInputStream;
import java.util.Arrays;

class Connector {
    public static void main(String[] args) throws Exception {
        String url = "jdbc:mysql://" + args[0] + "/demo?useSSL=false&useServerPrepStmts=true&emulateUnsupportedPstmts=false&socketTimeout=5000";
        try (Connection c = DriverManager.getConnection(url, "demo", "demo_local_only")) {
            c.setAutoCommit(false);
            byte[] bytes = new byte[130000];
            Arrays.fill(bytes, (byte) 45);
            try (PreparedStatement write = c.prepareStatement("insert into jm_people(id,phone,note,payload) values(?,?,?,?)");
                 PreparedStatement read = c.prepareStatement("select phone,note,payload from jm_people where phone = ?")) {
                for (int i = 2; i < 5; i++) {
                    write.setLong(1, i);
                    write.setString(2, "185" + i);
                    write.setString(3, "张三" + i);
                    write.setBinaryStream(4, new ByteArrayInputStream(bytes));
                    if (write.executeUpdate() != 1) throw new AssertionError("insert");
                    read.setString(1, "185" + i);
                    try (ResultSet rs = read.executeQuery()) {
                        if (!rs.next() || !rs.getString("phone").equals("185" + i)
                                || !rs.getString("note").equals("张三" + i)
                                || !Arrays.equals(bytes, rs.getBytes("payload"))) throw new AssertionError("read");
                    }
                }
            } finally { c.rollback(); }
            System.out.println("JDBC OK " + c.getMetaData().getDriverVersion());
        }
    }
}
