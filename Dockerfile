# Use Ubuntu as base image
FROM ubuntu:latest

# Update package list and install OpenSSH server
RUN apt-get update && \
    apt-get install -y openssh-server sudo && \
    apt-get clean && \
    rm -rf /var/lib/apt/lists/*

# Create the SSH directory
RUN mkdir /var/run/sshd

# Create a new user with home directory
RUN useradd -m -s /bin/bash myuser

# Set password for the user (change 'mypassword' to your desired password)
RUN echo 'myuser:mypassword' | chpasswd

# Add user to sudo group (optional - gives admin privileges)
RUN usermod -aG sudo myuser

# Configure SSH to allow password authentication
RUN sed -i 's/#PasswordAuthentication yes/PasswordAuthentication yes/' /etc/ssh/sshd_config && \
    sed -i 's/PasswordAuthentication no/PasswordAuthentication yes/' /etc/ssh/sshd_config

# Allow SSH login for the user
RUN sed -i 's/#PermitRootLogin prohibit-password/PermitRootLogin no/' /etc/ssh/sshd_config

# Expose SSH port
EXPOSE 22

# Start SSH service
CMD ["/usr/sbin/sshd", "-D"]